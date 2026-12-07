package plugin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/fxamacker/cbor/v2"
	"github.com/grafana/grafana-plugin-sdk-go/backend"
)

func TestStreamDatum(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/solarquery/api/v1/sec/datum/stream/datum" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if got := r.URL.Query().Get("nodeId"); got != "1" {
			t.Fatalf("missing query param: %s", got)
		}
		if r.Header.Get("accept") != "application/cbor" {
			t.Fatalf("unexpected accept header: %s", r.Header.Get("accept"))
		}
		payload := map[string]any{
			"success": true,
			"meta": []map[string]any{
				{
					"streamId": "abc",
					"objectId": 1,
					"sourceId": "/a",
					"zone":     "UTC",
					"kind":     "n",
					"i":        []string{"watts"},
				},
			},
			"data": []any{
				[]any{0, 1650667326308, 12326},
			},
		}
		buf, err := cbor.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal cbor: %v", err)
		}
		_, _ = w.Write(buf)
	}))
	defer server.Close()

	u, _ := url.Parse(server.URL)
	client, err := NewClient(u.Host, u.Host, nil, nil, server.Client())
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	params := url.Values{}
	params.Set("nodeId", "1")

	resp, err := client.StreamDatum(context.Background(), params)
	if err != nil {
		t.Fatalf("stream datum: %v", err)
	}

	if !resp.Success || len(resp.Meta) != 1 || len(resp.Data) != 1 {
		t.Fatalf("unexpected response: %#v", resp)
	}
	if row, ok := resp.Data[0].([]any); !ok || len(row) != 3 || !numericEq(row[2], 12326) {
		t.Fatalf("unexpected data payload: %#v", resp.Data[0])
	}
}

func TestStreamReading(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/solarquery/api/v1/sec/datum/stream/reading" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if got := r.URL.Query().Get("readingType"); got != "Difference" {
			t.Fatalf("missing readingType: %s", got)
		}
		payload := map[string]any{
			"success": true,
			"meta":    []any{},
			"data": []any{
				[]any{0, []any{1650667326308, nil}, []any{1, 2, 3}},
			},
		}
		buf, err := cbor.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal cbor: %v", err)
		}
		_, _ = w.Write(buf)
	}))
	defer server.Close()

	u, _ := url.Parse(server.URL)
	client, err := NewClient(u.Host, u.Host, nil, nil, server.Client())
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	params := url.Values{}
	params.Set("readingType", "Difference")

	resp, err := client.StreamReading(context.Background(), params)
	if err != nil {
		t.Fatalf("stream reading: %v", err)
	}

	if !resp.Success || len(resp.Data) != 1 {
		t.Fatalf("unexpected response: %#v", resp)
	}
	row, ok := resp.Data[0].([]any)
	if !ok || len(row) != 3 {
		t.Fatalf("unexpected data payload: %#v", resp.Data[0])
	}
	rangeVal, ok := row[1].([]any)
	if !ok || len(rangeVal) != 2 || !numericEq(rangeVal[0], 1650667326308) {
		t.Fatalf("unexpected range payload: %#v", row[1])
	}
}

func TestBuildQueryParamsAggregation(t *testing.T) {
	end := time.Date(2026, 12, 7, 8, 39, 30, 0, time.UTC)
	hours := func(n int) backend.TimeRange {
		return backend.TimeRange{From: end.Add(-time.Duration(n) * time.Hour), To: end}
	}

	tests := []struct {
		name          string
		aggregation   string
		combiningType string
		timeRange     backend.TimeRange
		expected      string
	}{
		{"auto short range raw", "auto", "", hours(6), ""},
		{"auto short range not combining", "auto", "none", hours(6), ""},
		{"auto short range combining", "auto", "Sum", hours(6), "FifteenMinute"},
		{"auto longest minute range combining", "auto", "Sum", hours(71), "FifteenMinute"},
		{"auto hour range combining", "auto", "Sum", hours(72), "Hour"},
		{"auto day range combining", "auto", "Sum", hours(63 * 24), "Day"},
		{"auto month range combining", "auto", "Sum", hours(367 * 24), "Month"},
		{"none raw", "None", "", hours(6), ""},
		{"none combining", "None", "Sum", hours(6), "FifteenMinute"},
		{"empty combining", "", "Average", hours(6), "FifteenMinute"},
		{"explicit combining", "FiveMinute", "Sum", hours(6), "FiveMinute"},
		{"explicit raw", "Day", "", hours(6), "Day"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			query := Query{
				QueryType:     QueryTypeList,
				NodeIDs:       []int64{1020},
				SourceIDs:     []string{"EM/Grid"},
				Aggregation:   tc.aggregation,
				CombiningType: tc.combiningType,
			}

			params := buildQueryParams(query, tc.timeRange)

			if got := params.Get("aggregation"); got != tc.expected {
				t.Fatalf("aggregation = %q, expected %q", got, tc.expected)
			}
			if tc.expected == "" && params.Has("aggregation") {
				t.Fatalf("unexpected aggregation parameter: %q", params["aggregation"])
			}
		})
	}
}

func numericEq(v any, expected int64) bool {
	got, err := toInt64(v)
	return err == nil && got == expected
}
