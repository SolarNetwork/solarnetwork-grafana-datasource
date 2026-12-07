package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/fxamacker/cbor/v2"
	"github.com/grafana/grafana-plugin-sdk-go/backend"
	"github.com/grafana/grafana-plugin-sdk-go/data"
)

// QueryType indicates whether it's a list or a reading request
type QueryType string

const (
	QueryTypeList    QueryType = "listDatum"
	QueryTypeReading QueryType = "datumReading"
)

// Query comes from the client
type Query struct {
	RefID            string    `json:"refId"`
	UseStreaming     bool      `json:"useStreaming"`
	QueryType        QueryType `json:"queryType"`
	NodeIDs          []int64   `json:"nodeIds"`
	SourceIDs        []string  `json:"sourceIds"`
	Metrics          []string  `json:"metrics"`
	Aggregation      string    `json:"aggregation"`
	CombiningType    string    `json:"combiningType,omitempty"`
	DatumReadingType string    `json:"datumReadingType,omitempty"`
}

func (q *Query) isCombining() bool {
	return q.CombiningType != "" && !strings.EqualFold(q.CombiningType, "none")
}

// Get a SolarQuery API client for the datasource relating to the given request
func (d *Datasource) GetQueryClient(ctx backend.PluginContext) (*Client, error) {
	settings := ctx.DataSourceInstanceSettings
	token, host, proxy, _, err := extractSettings(settings)
	if err != nil {
		return nil, fmt.Errorf("extract settings: %w", err)
	}

	secret := settings.DecryptedSecureJSONData["secret"]
	if secret == "" {
		return nil, fmt.Errorf("API secret not configured")
	}

	client, err := NewClient(host, proxy, &Credentials{Token: token, Secret: secret}, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("configure client: %w", err)
	}
	return client, nil
}

// QueryData handles queries sent from Grafana
func (d *Datasource) QueryData(ctx context.Context, req *backend.QueryDataRequest) (*backend.QueryDataResponse, error) {
	response := backend.NewQueryDataResponse()
	client, err := d.GetQueryClient(req.PluginContext)
	if err != nil {
		return nil, err
	}

	for _, q := range req.Queries {
		res := d.processQuery(ctx, client, q)
		response.Responses[q.RefID] = res
	}

	return response, nil
}

func extractSettings(settings *backend.DataSourceInstanceSettings) (token, host, proxy string, mqtt string, err error) {
	var jsonData map[string]interface{}
	if err := json.Unmarshal(settings.JSONData, &jsonData); err != nil {
		return "", "", "", "", fmt.Errorf("parse JSON data: %w", err)
	}

	if t, ok := jsonData["token"].(string); ok {
		token = t
	}
	if h, ok := jsonData["host"].(string); ok {
		host = h
	}
	if p, ok := jsonData["proxy"].(string); ok {
		// an empty proxy setting means no proxy
		proxy = p
	} else {
		// no proxy setting has been saved, so use the default the config editor shows
		proxy = DefaultProxy
	}
	if m, ok := jsonData["mqtt"].(string); ok {
		mqtt = m
	}

	// The host and proxy are returned as configured, so NewClient can use the
	// scheme of each and the path prefix of the proxy.
	return token, host, proxy, mqtt, nil
}

func (d *Datasource) processQuery(ctx context.Context, client *Client, backendQuery backend.DataQuery) backend.DataResponse {
	var response backend.DataResponse
	var query Query

	if err := json.Unmarshal(backendQuery.JSON, &query); err != nil {
		response.Error = fmt.Errorf("unmarshal query: %w", err)
		return response
	}
	query.RefID = backendQuery.RefID

	params := buildQueryParams(query, backendQuery.TimeRange)

	var frames data.Frames

	if query.isCombining() {
		params.Set("max", "1000");
		offset := 0;
		params.Set("offset", fmt.Sprintf("%d", offset));
		for {
			pagedResp, err := client.DatumList(ctx, params)
			if err != nil {
				response.Error = fmt.Errorf("query request: %w", err)
				return response
			}

			appendPageResponseToFrames(pagedResp, query, &frames)

			if pagedResp.Data.ReturnedResultCount < 1000 {
				break
			}
			offset += 1000
			params.Set("offset", fmt.Sprintf("%d", offset));
		}
	} else {
		var streamResp *StreamResponse
		var err error

		if query.QueryType == QueryTypeReading {
			streamResp, err = client.StreamReading(ctx, params)
		} else {
			streamResp, err = client.StreamDatum(ctx, params)
		}

		if err != nil {
			response.Error = fmt.Errorf("query request: %w", err)
			return response
		}

		if !streamResp.Success {
			response.Error = fmt.Errorf("query failed: %s", streamResp.Message)
			return response
		}

		frames, err = streamResponseToFrames(streamResp, query)
		if err != nil {
			response.Error = fmt.Errorf("convert response: %w", err)
			return response
		}
	}

	response.Frames = frames
	return response
}

func buildQueryParams(query Query, timeRange backend.TimeRange) url.Values {
	params := url.Values{}

	isCombining := query.isCombining()

	if len(query.NodeIDs) > 0 {
		nodeStrs := make([]string, len(query.NodeIDs))
		for i, n := range query.NodeIDs {
			nodeStrs[i] = strconv.FormatInt(n, 10)
		}
		params.Set("nodeIds", strings.Join(nodeStrs, ","))

		if isCombining && len(query.NodeIDs) > 1 {
			params.Set("nodeIdMaps", "-1:"+strings.Join(nodeStrs, ","))
		}
	}

	if len(query.SourceIDs) > 0 {
		params.Set("sourceIds", strings.Join(query.SourceIDs, ","))

		if isCombining {
			params.Set("sourceIdMaps", query.CombiningType+":"+strings.Join(query.SourceIDs, ","))
			params.Set("withoutTotalResultsCount", "true")
		}
	}

	if isCombining {
		params.Set("combiningType", query.CombiningType)
	}

	params.Set("startDate", timeRange.From.UTC().Format(time.RFC3339))
	params.Set("endDate", timeRange.To.UTC().Format(time.RFC3339))

	aggregation := ""
	if query.Aggregation == "auto" {
		dateDiff := int(timeRange.To.Sub(timeRange.From).Hours() / 24)
		if dateDiff > 366 {
			aggregation = "Month"
		} else if dateDiff > 62 {
			aggregation = "Day"
		} else if dateDiff > 2 {
			aggregation = "Hour"
		}
	} else if query.Aggregation != "" && query.Aggregation != "None" {
		aggregation = query.Aggregation
	}
	if aggregation == "" && isCombining {
		// SolarQuery combines aggregate results only, and rejects a combining query without one
		aggregation = "FifteenMinute"
	}
	if aggregation != "" {
		params.Set("aggregation", aggregation)
	}

	if query.QueryType == QueryTypeReading && query.DatumReadingType != "" {
		params.Set("readingType", query.DatumReadingType)
	}

	return params
}

func streamResponseToFrames(resp *StreamResponse, query Query) (data.Frames, error) {
	if len(resp.Meta) == 0 || len(resp.Data) == 0 {
		return data.Frames{}, nil
	}

	metaByIndex := make(map[int]*DatumStreamMetadata)
	for i := range resp.Meta {
		metaByIndex[i] = &resp.Meta[i]
	}

	rowsByStream := make(map[int][][]interface{})
	for _, rawRow := range resp.Data {
		row, ok := rawRow.([]interface{})
		if !ok || len(row) < 2 {
			continue
		}

		metaIdx, err := toInt(row[0])
		if err != nil {
			continue
		}

		rowsByStream[metaIdx] = append(rowsByStream[metaIdx], row)
	}

	var frames data.Frames

	for metaIdx, rows := range rowsByStream {
		meta, ok := metaByIndex[metaIdx]
		if !ok {
			continue
		}

		frame, err := buildFrame(meta, rows, query)
		if err != nil {
			continue
		}

		frames = append(frames, frame)
	}

	return frames, nil
}

func getFrame(frames data.Frames, name string) *data.Frame {
	for _, frame := range frames {
		if frame.Name == name {
			return frame
		}
	}
	return nil
}

func getField(frame *data.Frame, name string) *data.Field {
	for _, field := range frame.Fields {
		if field.Name == name {
			return field
		}
	}
	return nil
}

func appendPageResponseToFrames(resp *PageResponse, query Query, frames *data.Frames) {
	for _, e := range resp.Data.Results {
		frameName := fmt.Sprintf("%d %s", e.NodeId, e.SourceId)
		frame := getFrame(*frames, frameName)
		if frame == nil {
			frame = data.NewFrame(frameName)
			field := data.NewField("time", nil, []time.Time{})
			frame.Fields = append(frame.Fields, field)
			for _, m := range query.Metrics {
				field := data.NewField(m, nil, []float64{})
				frame.Fields = append(frame.Fields, field)
			}
			*frames = append(*frames, frame)
		}
		field := getField(frame, "time")
		field.Append(e.Created)
		for _, m := range query.Metrics {
			field := getField(frame, m)
			val, _ := toFloat64(e.Properties[m])
			field.Append(val)
		}
	}
}

// fieldInfo describes where a metric is located within the stream row layout.
type fieldInfo struct {
	propType string // "i" (instantaneous), "a" (accumulating), or "s" (status)
	index    int    // index within that property type
}

// buildFieldLookup creates a map from metric name to its location in the row.
func buildFieldLookup(meta *DatumStreamMetadata) map[string]fieldInfo {
	lookup := make(map[string]fieldInfo)
	for i, name := range meta.Instantaneous {
		lookup[name] = fieldInfo{"i", i}
	}
	for i, name := range meta.Accumulating {
		lookup[name] = fieldInfo{"a", i}
	}
	for i, name := range meta.Status {
		lookup[name] = fieldInfo{"s", i}
	}
	return lookup
}

// filterRequestedMetrics returns the subset of requested metrics that exist in the lookup.
func filterRequestedMetrics(requested []string, lookup map[string]fieldInfo) []string {
	var result []string
	for _, metric := range requested {
		if _, ok := lookup[metric]; ok {
			result = append(result, metric)
		}
	}
	return result
}

// parseTimestamp extracts the timestamp from a row, handling both datum and aggregate formats.
// For aggregate rows the SolarNetwork convention is that the datum timestamp is the START of the
// period (the first array element); the END timestamp (second element) is returned separately via
// endTs/hasEnd so callers can surface it as an additional field. Returns the start timestamp in
// milliseconds, the end timestamp, whether an end timestamp was present, whether the row is an
// aggregate row, and whether the start timestamp parsed successfully.
func parseTimestamp(row []interface{}) (ts, endTs int64, hasEnd, isAggregate, ok bool) {
	if len(row) < 2 {
		return 0, 0, false, false, false
	}

	if tsArray, isArr := row[1].([]interface{}); isArr && len(tsArray) >= 1 {
		// Aggregate format: [startTs, endTs] - the start is the datum timestamp.
		start, err := toInt64(tsArray[0])
		if err != nil {
			return 0, 0, false, true, false
		}
		if len(tsArray) >= 2 && tsArray[1] != nil {
			if e, err := toInt64(tsArray[1]); err == nil {
				endTs, hasEnd = e, true
			}
		}
		return start, endTs, hasEnd, true, true
	}

	// Datum format: single timestamp
	ts, err := toInt64(row[1])
	return ts, 0, false, false, err == nil
}

// extractFieldString extracts a status (string) field value from a row at the given index.
// Aggregate status cells are wrapped in a single-element array; the first element is used.
func extractFieldString(row []interface{}, rowIdx int) string {
	if rowIdx < 0 || rowIdx >= len(row) || row[rowIdx] == nil {
		return ""
	}
	v := row[rowIdx]
	if arr, ok := v.([]interface{}); ok {
		if len(arr) == 0 || arr[0] == nil {
			return ""
		}
		v = arr[0]
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprintf("%v", v)
}

// extractFieldValue extracts a field value from a row at the given index.
// For aggregate rows, extracts the first element (avg for instantaneous, diff for accumulating).
func extractFieldValue(row []interface{}, rowIdx int, isAggregate bool) float64 {
	if rowIdx >= len(row) || row[rowIdx] == nil {
		return 0
	}

	if isAggregate {
		if arr, ok := row[rowIdx].([]interface{}); ok && len(arr) > 0 {
			val, _ := toFloat64(arr[0])
			return val
		}
		return 0
	}

	val, _ := toFloat64(row[rowIdx])
	return val
}

// calculateRowIndex returns the index within a row where a field's value is located.
func calculateRowIndex(info fieldInfo, iLen, aLen int) int {
	switch info.propType {
	case "i":
		return 2 + info.index
	case "a":
		return 2 + iLen + info.index
	case "s":
		return 2 + iLen + aLen + info.index
	}
	return -1
}

func buildFrame(meta *DatumStreamMetadata, rows [][]interface{}, query Query) (*data.Frame, error) {
	fieldLookup := buildFieldLookup(meta)
	wantedFields := filterRequestedMetrics(query.Metrics, fieldLookup)

	if len(wantedFields) == 0 {
		return nil, fmt.Errorf("no matching fields")
	}

	frameName := meta.SourceID
	if meta.ObjectID != 0 {
		frameName = fmt.Sprintf("%d %s", meta.ObjectID, meta.SourceID)
	}

	frame := data.NewFrame(frameName)
	frame.RefID = query.RefID

	times := make([]time.Time, 0, len(rows))
	endTimes := make([]*time.Time, 0, len(rows))
	anyEnd := false

	floatArrays := make(map[string][]float64)
	stringArrays := make(map[string][]string)
	for _, field := range wantedFields {
		if fieldLookup[field].propType == "s" {
			stringArrays[field] = make([]string, 0, len(rows))
		} else {
			floatArrays[field] = make([]float64, 0, len(rows))
		}
	}

	iLen := len(meta.Instantaneous)
	aLen := len(meta.Accumulating)

	for _, row := range rows {
		ts, endTs, hasEnd, isAggregate, ok := parseTimestamp(row)
		if !ok {
			continue
		}
		times = append(times, time.UnixMilli(ts))
		if hasEnd {
			end := time.UnixMilli(endTs)
			endTimes = append(endTimes, &end)
			anyEnd = true
		} else {
			endTimes = append(endTimes, nil)
		}

		for _, fieldName := range wantedFields {
			info := fieldLookup[fieldName]
			rowIdx := calculateRowIndex(info, iLen, aLen)
			if info.propType == "s" {
				stringArrays[fieldName] = append(stringArrays[fieldName], extractFieldString(row, rowIdx))
			} else {
				floatArrays[fieldName] = append(floatArrays[fieldName], extractFieldValue(row, rowIdx, isAggregate))
			}
		}
	}

	frame.Fields = append(frame.Fields, data.NewField("Time", nil, times))
	for _, field := range wantedFields {
		if fieldLookup[field].propType == "s" {
			frame.Fields = append(frame.Fields, data.NewField(field, nil, stringArrays[field]))
		} else {
			frame.Fields = append(frame.Fields, data.NewField(field, nil, floatArrays[field]))
		}
	}
	// Aggregate rows carry the period-end timestamp; expose it as a nullable extra field.
	if anyEnd {
		frame.Fields = append(frame.Fields, data.NewField("endTimestamp", nil, endTimes))
	}

	return frame, nil
}

func toInt(v interface{}) (int, error) {
	i, err := toInt64(v)
	return int(i), err
}

func toInt64(v interface{}) (int64, error) {
	switch n := v.(type) {
	case int:
		return int64(n), nil
	case int64:
		return n, nil
	case uint64:
		return int64(n), nil
	case float64:
		return int64(n), nil
	case json.Number:
		return n.Int64()
	case big.Int:
		return n.Int64(), nil
	case *big.Int:
		return n.Int64(), nil
	default:
		return 0, fmt.Errorf("cannot convert %T to int64", v)
	}
}

func toFloat64(v interface{}) (float64, error) {
	switch n := v.(type) {
	case int:
		return float64(n), nil
	case int64:
		return float64(n), nil
	case uint64:
		return float64(n), nil
	case float64:
		return n, nil
	case json.Number:
		return n.Float64()
	case big.Int:
		f, _ := new(big.Float).SetInt(&n).Float64()
		return f, nil
	case *big.Int:
		f, _ := new(big.Float).SetInt(n).Float64()
		return f, nil
	case cbor.Tag:
		// SolarNetwork can send numbers as CBOR tags (RFC 7049 section 2.4).
		switch n.Number {
		case 2, 3: // (negative) bignum, in case it arrives as a raw tag rather than big.Int
			if b, ok := n.Content.([]byte); ok {
				bi := new(big.Int).SetBytes(b)
				if n.Number == 3 {
					// Negative bignum encodes -1 - n.
					bi.Sub(big.NewInt(-1), bi)
				}
				f, _ := new(big.Float).SetInt(bi).Float64()
				return f, nil
			}
		case 4: // decimal fraction: mantissa * 10^exponent
			if content, ok := n.Content.([]interface{}); ok && len(content) == 2 {
				exp, _ := toInt64(content[0])
				mantissa, _ := toFloat64(content[1])
				return mantissa * math.Pow10(int(exp)), nil
			}
		}
		return 0, fmt.Errorf("unsupported CBOR tag %d", n.Number)
	default:
		return 0, fmt.Errorf("cannot convert %T to float64", v)
	}
}

// DatumStreamMetadata describes a datum stream's metadata
type DatumStreamMetadata struct {
	StreamID       string            `cbor:"streamId"`
	ObjectID       int64             `cbor:"objectId"`
	SourceID       string            `cbor:"sourceId"`
	Zone           string            `cbor:"zone"`
	Kind           string            `cbor:"kind"`
	Location       map[string]string `cbor:"location,omitempty"`
	Instantaneous  []string          `cbor:"i,omitempty"`
	Accumulating   []string          `cbor:"a,omitempty"`
	Status         []string          `cbor:"s,omitempty"`
	OtherFieldData any               `cbor:"-"` // could be more in the future (from the API, that is)
}

// StreamResponse wraps datum stream responses. The Data field is left as is
// such that it can be decoded differently based on whether it's aggregated
type StreamResponse struct {
	Success bool                  `cbor:"success"`
	Meta    []DatumStreamMetadata `cbor:"meta"`
	Data    []any                 `cbor:"data"`
	Message string                `cbor:"message,omitempty"`
}


type PageResultEntry struct {
	Created    time.Time
	LocalDate  string
	LocalTime  string
	NodeId     int
	SourceId   string
	Properties map[string]any
}

type PageResponseData struct {
	Results             []PageResultEntry `cbor:"results"`
	ReturnedResultCount int               `cbor:"returnedResultCount"`
}

type PageResponse struct {
	Success             bool                  `cbor:"success"`
	Data                PageResponseData      `cbor:"data"`
	Message             string                `cbor:"message,omitempty"`
}

// StreamDatum requests /datum/stream/datum
func (c *Client) StreamDatum(ctx context.Context, params url.Values) (*StreamResponse, error) {
	return c.streamRequest(ctx, "/solarquery/api/v1/sec/datum/stream/datum", params)
}

// StreamReading requests /datum/stream/reading
func (c *Client) StreamReading(ctx context.Context, params url.Values) (*StreamResponse, error) {
	return c.streamRequest(ctx, "/solarquery/api/v1/sec/datum/stream/reading", params)
}

// Datum requests /datum/list
func (c *Client) DatumList(ctx context.Context, params url.Values) (*PageResponse, error) {
	return c.pageRequest(ctx, "/solarquery/api/v1/sec/datum/list", params)
}

func (c *Client) streamRequest(ctx context.Context, path string, params url.Values) (*StreamResponse, error) {
	resp, err := c.Request(ctx, GET, path, params, nil, "application/cbor", true)
	if err != nil {
		return nil, extractErrorResponse(resp, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read stream response: %w", err)
	}

	var parsed StreamResponse
	if err := cbor.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode stream response: %w", err)
	}

	return &parsed, nil
}

func (c *Client) pageRequest(ctx context.Context, path string, params url.Values) (*PageResponse, error) {
	resp, err := c.Request(ctx, GET, path, params, nil, "application/cbor", true)
	if err != nil {
		return nil, extractErrorResponse(resp, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read page response: %w", err)
	}

	var parsed PageResponse
	if err := cbor.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode page response: %w", err)
	}

	return &parsed, nil
}

// extractErrorResponse attempts to extract a more detailed error message from
// the response body when a request fails so that it can be displayed in Grafana directly
func extractErrorResponse(resp *http.Response, originalErr error) error {
	if resp == nil || resp.Body == nil {
		return originalErr
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil || len(body) == 0 {
		return originalErr
	}

	// Try to decode as CBOR first to get structured error message
	var parsed StreamResponse
	if cbor.Unmarshal(body, &parsed) == nil && parsed.Message != "" {
		return fmt.Errorf("%w (message: %s)", originalErr, parsed.Message)
	}

	// Fall back to plain text body
	return fmt.Errorf("%w (body: %s)", originalErr, string(body))
}

func (e *PageResultEntry) UnmarshalCBOR(data []byte) error {
	var raw map[string]cbor.RawMessage

	if err := cbor.Unmarshal(data, &raw); err != nil {
		return err
	}

	e.Properties = make(map[string]any)

	for k, v := range raw {
		switch k {
		case "created":
			var s string
			if err := cbor.Unmarshal(v, &s); err != nil {
				return err
			}
			t, err := time.Parse("2006-01-02 15:04:05Z07:00", s)
			if err != nil {
				return err
			}
			e.Created = t

		case "localDate":
			if err := cbor.Unmarshal(v, &e.LocalDate); err != nil {
				return err
			}

		case "localTime":
			if err := cbor.Unmarshal(v, &e.LocalTime); err != nil {
				return err
			}

		case "nodeId":
			if err := cbor.Unmarshal(v, &e.NodeId); err != nil {
				return err
			}

		case "sourceId":
			if err := cbor.Unmarshal(v, &e.SourceId); err != nil {
				return err
			}

		default:
			var value any
			if err := cbor.Unmarshal(v, &value); err != nil {
				return err
			}
			e.Properties[k] = value
		}
	}

	return nil
}
