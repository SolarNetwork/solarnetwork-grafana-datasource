package plugin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/grafana/grafana-plugin-sdk-go/backend"
)

const testAPIPath = "/solarquery/api/v1/sec/nodes"

func TestParseEndpoint(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		expected Endpoint
	}{
		{"bare host", "data.solarnetwork.net",
			Endpoint{Scheme: "https", Host: "data.solarnetwork.net"}},
		{"bare host with port", "solarnode.local:8080",
			Endpoint{Scheme: "https", Host: "solarnode.local:8080"}},
		{"bare host with path", "query.solarnetwork.net/1m",
			Endpoint{Scheme: "https", Host: "query.solarnetwork.net", PathPrefix: "/1m"}},
		{"https url", "https://data.solarnetwork.net",
			Endpoint{Scheme: "https", Host: "data.solarnetwork.net"}},
		{"http url", "http://solarnode.local:8080",
			Endpoint{Scheme: "http", Host: "solarnode.local:8080"}},
		{"upper case scheme", "HTTP://solarnode.local",
			Endpoint{Scheme: "http", Host: "solarnode.local"}},
		{"path prefix", "https://query.solarnetwork.net/1m",
			Endpoint{Scheme: "https", Host: "query.solarnetwork.net", PathPrefix: "/1m"}},
		{"trailing slash", "http://solarnode.local/unfiltered/",
			Endpoint{Scheme: "http", Host: "solarnode.local", PathPrefix: "/unfiltered"}},
		{"root path", "http://solarnode.local/",
			Endpoint{Scheme: "http", Host: "solarnode.local"}},
		{"surrounding space", "  http://solarnode.local  ",
			Endpoint{Scheme: "http", Host: "solarnode.local"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseEndpoint(tc.input)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.expected {
				t.Fatalf("expected %+v, got %+v", tc.expected, got)
			}
		})
	}
}

func TestParseEndpointInvalid(t *testing.T) {
	cases := []struct {
		name  string
		input string
	}{
		{"empty", ""},
		{"blank", "   "},
		{"unsupported scheme", "mqtts://solarnode.local:8885"},
		{"no host", "http://"},
		{"path only", "http:///unfiltered"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := ParseEndpoint(tc.input); err == nil {
				t.Fatalf("expected an error, got %+v", got)
			}
		})
	}
}

func TestNewClientDefaults(t *testing.T) {
	client, err := NewClient("", "", nil, nil, nil)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	expected := Endpoint{Scheme: "https", Host: DefaultHost}
	if client.Host != expected {
		t.Fatalf("expected host %+v, got %+v", expected, client.Host)
	}
	if client.Proxy != nil {
		t.Fatalf("expected no proxy, got %+v", *client.Proxy)
	}
	if client.HTTPClient != http.DefaultClient {
		t.Fatalf("expected the default HTTP client")
	}
}

func TestNewClientHostPathIgnoredProxyPathKept(t *testing.T) {
	client, err := NewClient("http://solarnode.local:8080/ignored",
		"http://solarnode.local:8080/unfiltered/", nil, nil, nil)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	expectedHost := Endpoint{Scheme: "http", Host: "solarnode.local:8080"}
	if client.Host != expectedHost {
		t.Fatalf("expected host %+v, got %+v", expectedHost, client.Host)
	}

	expectedProxy := Endpoint{Scheme: "http", Host: "solarnode.local:8080", PathPrefix: "/unfiltered"}
	if client.Proxy == nil {
		t.Fatalf("expected proxy %+v, got none", expectedProxy)
	}
	if *client.Proxy != expectedProxy {
		t.Fatalf("expected proxy %+v, got %+v", expectedProxy, *client.Proxy)
	}
}

func TestNewClientInvalid(t *testing.T) {
	if _, err := NewClient("ftp://solarnode.local", "", nil, nil, nil); err == nil {
		t.Fatalf("expected an error for an invalid host")
	}
	if _, err := NewClient("solarnode.local", "ftp://solarnode.local", nil, nil, nil); err == nil {
		t.Fatalf("expected an error for an invalid proxy")
	}
}

// A request sent to a proxy with a path prefix, over plain HTTP, must be
// signed for the API host and the path without the prefix.
func TestRequestProxyPathPrefix(t *testing.T) {
	const apiHost = "solarnode.example:8080"
	creds := &Credentials{Token: "test-token", Secret: "test-secret"}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil {
			t.Errorf("expected a plain HTTP request")
		}
		if r.URL.Path != "/unfiltered"+testAPIPath {
			t.Errorf("unexpected request path: %s", r.URL.Path)
		}
		if r.Host != apiHost {
			t.Errorf("unexpected Host header: %s", r.Host)
		}

		date, err := http.ParseTime(r.Header.Get("x-sn-date"))
		if err != nil {
			t.Errorf("parse x-sn-date: %v", err)
			return
		}
		signedHeaders := map[string]string{
			"accept":    r.Header.Get("accept"),
			"host":      apiHost,
			"x-sn-date": r.Header.Get("x-sn-date"),
		}
		expected := GenerateAuthHeader(creds.Token, creds.Secret, "GET", testAPIPath,
			r.URL.RawQuery, signedHeaders, "", date)
		if got := r.Header.Get("authorization"); got != expected {
			t.Errorf("unexpected authorization:\nexpected %s\n     got %s", expected, got)
		}
	}))
	defer server.Close()

	client, err := NewClient("http://"+apiHost, server.URL+"/unfiltered", creds, nil, server.Client())
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	params := url.Values{}
	params.Set("nodeIds", "123")

	resp, err := client.Request(context.Background(), GET, testAPIPath, params, nil, "application/cbor", true)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	resp.Body.Close()
}

// With no proxy configured, a request goes to the host using the scheme of
// the host.
func TestRequestPlainHTTPHost(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil {
			t.Errorf("expected a plain HTTP request")
		}
		if r.URL.Path != testAPIPath {
			t.Errorf("unexpected request path: %s", r.URL.Path)
		}
	}))
	defer server.Close()

	client, err := NewClient(server.URL, "", nil, nil, server.Client())
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	resp, err := client.Request(context.Background(), GET, testAPIPath, nil, nil, "", true)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	resp.Body.Close()
}

// A request that does not ask for the proxy goes to the host, without the
// path prefix of the proxy.
func TestRequestSkipsProxyWhenNotRequested(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != testAPIPath {
			t.Errorf("unexpected request path: %s", r.URL.Path)
		}
	}))
	defer server.Close()

	// nothing listens on the proxy address, so the request only succeeds if it is sent to the host
	client, err := NewClient(server.URL, "http://127.0.0.1:1/unfiltered", nil, nil, server.Client())
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	resp, err := client.Request(context.Background(), GET, testAPIPath, nil, nil, "", false)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	resp.Body.Close()
}

func TestExtractSettingsKeepsHostAndProxyURLs(t *testing.T) {
	settings := &backend.DataSourceInstanceSettings{
		JSONData: []byte(`{
			"token": "test-token",
			"host": "http://solarnode.local:8080",
			"proxy": "http://solarnode.local:8080/unfiltered",
			"mqtt": "mqtts://flux.example:8885"
		}`),
	}

	token, host, proxy, mqtt, err := extractSettings(settings)
	if err != nil {
		t.Fatalf("extract settings: %v", err)
	}
	if token != "test-token" {
		t.Fatalf("unexpected token: %s", token)
	}
	if host != "http://solarnode.local:8080" {
		t.Fatalf("unexpected host: %s", host)
	}
	if proxy != "http://solarnode.local:8080/unfiltered" {
		t.Fatalf("unexpected proxy: %s", proxy)
	}
	if mqtt != "mqtts://flux.example:8885" {
		t.Fatalf("unexpected mqtt: %s", mqtt)
	}
}

// A missing proxy setting uses the default proxy, but an empty one means no
// proxy.
func TestExtractSettingsProxyDefault(t *testing.T) {
	cases := []struct {
		name     string
		jsonData string
		expected string
	}{
		{"missing", `{"token":"test-token"}`, DefaultProxy},
		{"null", `{"token":"test-token","proxy":null}`, DefaultProxy},
		{"empty", `{"token":"test-token","proxy":""}`, ""},
		{"configured", `{"token":"test-token","proxy":"https://query.solarnetwork.net/1m"}`,
			"https://query.solarnetwork.net/1m"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			settings := &backend.DataSourceInstanceSettings{JSONData: []byte(tc.jsonData)}
			_, _, proxy, _, err := extractSettings(settings)
			if err != nil {
				t.Fatalf("extract settings: %v", err)
			}
			if proxy != tc.expected {
				t.Fatalf("expected proxy %q, got %q", tc.expected, proxy)
			}
		})
	}
}

// The default proxy constant has to be usable as a proxy endpoint.
func TestDefaultProxyEndpoint(t *testing.T) {
	client, err := NewClient("", DefaultProxy, nil, nil, nil)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	expected := Endpoint{Scheme: "https", Host: "query.solarnetwork.net"}
	if client.Proxy == nil {
		t.Fatalf("expected proxy %+v, got none", expected)
	}
	if *client.Proxy != expected {
		t.Fatalf("expected proxy %+v, got %+v", expected, *client.Proxy)
	}
}
