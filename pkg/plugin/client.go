package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type HTTPMethod string

const (
	GET HTTPMethod = "GET"
)

type Credentials struct {
	Token  string
	Secret string
}

const DefaultHost = "data.solarnetwork.net"

// DefaultProxy is the proxy used when a data source has no proxy setting: the
// SolarNetwork 10 minute caching proxy. It must match the default the config
// editor shows, DEFAULT_PROXY_URL in src/types.ts.
const DefaultProxy = "https://query.solarnetwork.net"

// DefaultScheme is the URL scheme used when a host or proxy setting does not
// include one.
const DefaultScheme = "https"

// Endpoint is a place requests can be sent to: a URL scheme, a host (with an
// optional port), and an optional path prefix.
type Endpoint struct {
	Scheme     string
	Host       string
	PathPrefix string
}

// ParseEndpoint parses a host or proxy setting value into an Endpoint.
//
// The value can be a bare host such as "data.solarnetwork.net" or
// "solarnode.local:8080", or a URL such as "http://solarnode.local:8080" or
// "https://query.solarnetwork.net/1m". The scheme defaults to https and must
// be http or https. Any path is returned as the path prefix, without a
// trailing slash. A query or fragment is ignored.
func ParseEndpoint(value string) (Endpoint, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return Endpoint{}, errors.New("no host")
	}
	if !strings.Contains(value, "://") {
		value = DefaultScheme + "://" + value
	}

	u, err := url.Parse(value)
	if err != nil {
		return Endpoint{}, err
	}

	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return Endpoint{}, fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return Endpoint{}, errors.New("no host")
	}

	return Endpoint{
		Scheme:     scheme,
		Host:       u.Host,
		PathPrefix: strings.TrimRight(u.Path, "/"),
	}, nil
}

var (
	ErrAuthentication = errors.New("authentication failed")
	ErrConnection     = errors.New("connection failed")
	ErrRetryExhausted = errors.New("retry attempts exhausted")
)

type RetryConfig struct {
	Total         int
	BackoffFactor time.Duration
	StatusCodes   []int
}

type Client struct {
	// Host is the API host. Its host value is signed and sent as the Host
	// header of every request. Requests are sent here when no proxy is used.
	// It never has a path prefix.
	Host Endpoint

	// Proxy is an optional place to send requests instead of Host. Its path
	// prefix is added to the path of each request, but is not part of the
	// signed path.
	Proxy *Endpoint

	Credentials *Credentials
	Retry       *RetryConfig
	HTTPClient  *http.Client
}

// NewClient creates a client for an API host, with an optional proxy to send
// requests to.
//
// The host and proxy values are parsed with ParseEndpoint, so each can be a
// bare host or a URL, and the scheme of each is used: a plain "http://" host
// or proxy is connected to without TLS. Any path in the host value is ignored.
// A path in the proxy value is kept as a prefix on the path of each request.
func NewClient(host, proxy string, credentials *Credentials, retry *RetryConfig, httpClient *http.Client) (*Client, error) {
	if strings.TrimSpace(host) == "" {
		host = DefaultHost
	}
	hostEndpoint, err := ParseEndpoint(host)
	if err != nil {
		return nil, fmt.Errorf("invalid host %q: %w", host, err)
	}
	// API paths are absolute on the API host, so a path here has no meaning
	hostEndpoint.PathPrefix = ""

	var proxyEndpoint *Endpoint
	if strings.TrimSpace(proxy) != "" {
		p, err := ParseEndpoint(proxy)
		if err != nil {
			return nil, fmt.Errorf("invalid proxy %q: %w", proxy, err)
		}
		proxyEndpoint = &p
	}

	if httpClient == nil {
		httpClient = http.DefaultClient
	}

	return &Client{
		Host:        hostEndpoint,
		Proxy:       proxyEndpoint,
		Credentials: credentials,
		Retry:       retry,
		HTTPClient:  httpClient,
	}, nil
}

func (c *Client) shouldRetry(status int) bool {
	if c.Retry == nil || c.Retry.Total <= 0 {
		return false
	}
	for _, s := range c.Retry.StatusCodes {
		if s == status {
			return true
		}
	}
	return false
}

// Request performs an authenticated request to the SolarNetwork API
func (c *Client) Request(ctx context.Context, method HTTPMethod, path string, params url.Values, data interface{}, accept string, useProxy bool) (*http.Response, error) {
	if accept == "" {
		accept = "application/json"
	}

	attempt := 0
	for {
		req, err := c.prepareRequest(ctx, method, path, params, data, accept, useProxy)
		if err != nil {
			return nil, err
		}

		resp, err := c.HTTPClient.Do(req)
		if err != nil {
			if c.shouldRetry(http.StatusServiceUnavailable) && attempt < c.Retry.Total {
				attempt++
				c.backoff(attempt)
				continue
			}
			return nil, fmt.Errorf("%w: %v", ErrConnection, err)
		}

		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return resp, fmt.Errorf("%w: status %d", ErrAuthentication, resp.StatusCode)
		}

		if c.shouldRetry(resp.StatusCode) && attempt < c.Retry.Total {
			resp.Body.Close()
			attempt++
			c.backoff(attempt)
			continue
		}

		if resp.StatusCode >= http.StatusBadRequest {
			return resp, fmt.Errorf("request failed with status %d", resp.StatusCode)
		}

		return resp, nil
	}
}

func (c *Client) backoff(attempt int) {
	if c.Retry == nil || c.Retry.BackoffFactor <= 0 {
		return
	}
	delay := time.Duration(attempt) * c.Retry.BackoffFactor
	time.Sleep(delay)
}

func (c *Client) prepareRequest(ctx context.Context, method HTTPMethod, path string, params url.Values, data interface{}, accept string, useProxy bool) (*http.Request, error) {
	now := time.Now().UTC()
	headers := map[string]string{
		"accept":    accept,
		"host":      c.Host.Host,
		"x-sn-date": GetXSnDate(now),
	}

	var bodyBytes []byte
	if data != nil {
		var err error
		bodyBytes, err = json.Marshal(data)
		if err != nil {
			return nil, fmt.Errorf("encode body: %w", err)
		}
	}

	if c.Credentials != nil {
		paramString := ""
		if params != nil {
			paramString = params.Encode()
		}
		auth := GenerateAuthHeader(
			c.Credentials.Token,
			c.Credentials.Secret,
			string(method),
			path,
			paramString,
			headers,
			string(bodyBytes),
			now,
		)
		headers["authorization"] = auth
	}

	// The signature above always covers the API host and path. A proxy only
	// changes where the request is sent: its scheme, host, and path prefix.
	target := c.Host
	if useProxy && c.Proxy != nil {
		target = *c.Proxy
	}

	u := url.URL{
		Scheme: target.Scheme,
		Host:   target.Host,
		Path:   target.PathPrefix + path,
	}
	if params != nil {
		u.RawQuery = params.Encode()
	}

	var body io.Reader
	if len(bodyBytes) > 0 {
		body = bytes.NewReader(bodyBytes)
	}

	req, err := http.NewRequestWithContext(ctx, string(method), u.String(), body)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}

	req.Host = c.Host.Host
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if len(bodyBytes) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}

	return req, nil
}
