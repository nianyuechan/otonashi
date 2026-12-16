package control

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

type logQueryRecorder struct {
	queries []LogQuery
}

func (r *logQueryRecorder) serve(_ context.Context, query LogQuery) (LogResponse, error) {
	r.queries = append(r.queries, query)
	entries := []LogEntry{
		{Seq: 1, Time: "2026-12-09T01:02:03.456+08:00", Level: "INFO", Message: "plugin storage opened",
			Attrs: []LogAttr{{Key: "path", Value: "[path]/plugin-state.sqlite"}}},
		{Seq: 2, Time: "2026-12-09T01:02:04.001+08:00", Level: "WARN", Message: "render slow",
			Attrs: []LogAttr{{Key: "latency_ms", Value: "686"}}},
		{Seq: 3, Time: "2026-12-09T01:02:05.500+08:00", Level: "ERROR", Message: "render unreachable",
			Attrs: []LogAttr{{Key: "url", Value: "http://127.0.0.1:18080/v1/render"}}},
	}
	filtered := make([]LogEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.Seq <= query.Since {
			continue
		}
		if query.Level == LogLevelWarn && entry.Level == "INFO" {
			continue
		}
		if query.Level == LogLevelError && entry.Level != "ERROR" {
			continue
		}
		if query.Keyword != "" && !strings.Contains(strings.ToLower(entry.Message), strings.ToLower(query.Keyword)) {
			continue
		}
		filtered = append(filtered, entry)
	}
	return LogResponse{
		Entries:        filtered,
		LatestSeq:      3,
		TotalCaptured:  3,
		Capacity:       256,
		DroppedTotal:   0,
		EffectiveLevel: "info",
	}, nil
}

func TestLogsRequiresAuthentication(t *testing.T) {
	server := startTestServer(t, Options{Logs: (&logQueryRecorder{}).serve})
	result := doRequest(t, sessionClient(t), http.MethodGet, baseURL(server)+"/api/logs", nil, nil)
	if result.status != http.StatusUnauthorized {
		t.Fatalf("anonymous /api/logs status = %d, want 401", result.status)
	}
	if got := result.headers.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("anonymous Cache-Control = %q, want no-store", got)
	}
	overview := doRequest(t, sessionClient(t), http.MethodGet, baseURL(server)+"/api/overview", nil, nil)
	if overview.status != http.StatusUnauthorized {
		t.Fatalf("anonymous /api/overview status = %d, want 401", overview.status)
	}
}

func TestLogsServesEntriesAndMetadata(t *testing.T) {
	recorder := &logQueryRecorder{}
	server := startTestServer(t, Options{Logs: recorder.serve})
	result := doRequest(t, sessionClient(t), http.MethodGet, baseURL(server)+"/api/logs", nil, bearer())
	if result.status != http.StatusOK {
		t.Fatalf("status = %d body = %s", result.status, result.body)
	}
	if got := result.headers.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if got := result.headers.Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Fatalf("Content-Type = %q", got)
	}
	entries, ok := result.decoded["entries"].([]any)
	if !ok || len(entries) != 3 {
		t.Fatalf("entries = %#v", result.decoded["entries"])
	}
	first, _ := entries[0].(map[string]any)
	if first["msg"] != "plugin storage opened" || first["level"] != "INFO" {
		t.Fatalf("first entry = %#v", first)
	}
	if first["seq"] != float64(1) {
		t.Fatalf("first seq = %#v", first["seq"])
	}
	attrs, ok := first["attrs"].([]any)
	if !ok || len(attrs) != 1 {
		t.Fatalf("attrs = %#v", first["attrs"])
	}
	attr, _ := attrs[0].(map[string]any)
	if attr["key"] != "path" || attr["value"] != "[path]/plugin-state.sqlite" {
		t.Fatalf("attr = %#v", attr)
	}
	for _, field := range []string{"latest_seq", "total_captured", "capacity", "dropped_total", "effective_level"} {
		if _, ok := result.decoded[field]; !ok {
			t.Fatalf("response missing %q: %#v", field, result.decoded)
		}
	}
	if result.decoded["effective_level"] != "info" || result.decoded["capacity"] != float64(256) {
		t.Fatalf("metadata = %#v", result.decoded)
	}
	if len(recorder.queries) != 1 {
		t.Fatalf("query count = %d", len(recorder.queries))
	}
	if recorder.queries[0] != (LogQuery{Level: LogLevelAll, Limit: DefaultLogLimit}) {
		t.Fatalf("default query = %+v", recorder.queries[0])
	}
}

func TestLogsAppliesFiltersAndIncrementalSince(t *testing.T) {
	recorder := &logQueryRecorder{}
	server := startTestServer(t, Options{Logs: recorder.serve})
	client := sessionClient(t)

	warn := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/logs?level=warn", nil, bearer())
	if warn.status != http.StatusOK {
		t.Fatalf("warn status = %d", warn.status)
	}
	entries, _ := warn.decoded["entries"].([]any)
	if len(entries) != 2 {
		t.Fatalf("warn entries = %#v", warn.decoded["entries"])
	}

	only := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/logs?level=error&q=unreachable&limit=5", nil, bearer())
	entries, _ = only.decoded["entries"].([]any)
	if len(entries) != 1 {
		t.Fatalf("filtered entries = %#v", only.decoded["entries"])
	}
	last := recorder.queries[len(recorder.queries)-1]
	if last.Level != LogLevelError || last.Keyword != "unreachable" || last.Limit != 5 {
		t.Fatalf("forwarded query = %+v", last)
	}

	incremental := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/logs?since=2", nil, bearer())
	entries, _ = incremental.decoded["entries"].([]any)
	if len(entries) != 1 {
		t.Fatalf("since entries = %#v", incremental.decoded["entries"])
	}
	entry, _ := entries[0].(map[string]any)
	if entry["seq"] != float64(3) {
		t.Fatalf("since entry = %#v", entry)
	}
	if recorder.queries[len(recorder.queries)-1].Since != 2 {
		t.Fatalf("since was not forwarded: %+v", recorder.queries[len(recorder.queries)-1])
	}
}

func TestLogsRejectsInvalidQueries(t *testing.T) {
	recorder := &logQueryRecorder{}
	server := startTestServer(t, Options{Logs: recorder.serve})
	client := sessionClient(t)
	cases := []string{
		"?level=bogus",
		"?level=debug",
		"?limit=0",
		"?limit=-1",
		"?limit=201",
		"?limit=abc",
		"?limit=1.5",
		"?since=-1",
		"?since=abc",
		"?since=1.5",
		"?level=all&level=warn",
		"?limit=10&limit=20",
		"?q=" + strings.Repeat("x", MaxLogKeywordRunes+1),
	}
	for _, suffix := range cases {
		result := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/logs"+suffix, nil, bearer())
		if result.status != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400 (body %s)", suffix, result.status, result.body)
		}
		envelope, ok := result.decoded["error"].(map[string]any)
		if !ok || envelope["code"] != "invalid_query" || envelope["message"] == "" {
			t.Fatalf("%s error envelope = %#v", suffix, result.decoded)
		}
	}
	if len(recorder.queries) != 0 {
		t.Fatalf("invalid queries reached the provider: %+v", recorder.queries)
	}
}

func TestLogsAcceptsBoundaryParameters(t *testing.T) {
	recorder := &logQueryRecorder{}
	server := startTestServer(t, Options{Logs: recorder.serve})
	client := sessionClient(t)
	for _, suffix := range []string{"?limit=1", "?limit=200", "?since=0", "?level=", "?q=", "?q=" + strings.Repeat("x", MaxLogKeywordRunes)} {
		result := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/logs"+suffix, nil, bearer())
		if result.status != http.StatusOK {
			t.Fatalf("%s status = %d body = %s", suffix, result.status, result.body)
		}
	}
}

func TestLogsReportsUnavailableProvider(t *testing.T) {
	server := startTestServer(t, Options{})
	result := doRequest(t, sessionClient(t), http.MethodGet, baseURL(server)+"/api/logs", nil, bearer())
	if result.status != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", result.status)
	}
	envelope, _ := result.decoded["error"].(map[string]any)
	if envelope["code"] != "logs_unavailable" {
		t.Fatalf("error envelope = %#v", result.decoded)
	}
}

func TestLogsReportsProviderFailure(t *testing.T) {
	server := startTestServer(t, Options{Logs: func(context.Context, LogQuery) (LogResponse, error) {
		return LogResponse{}, errors.New("boom")
	}})
	result := doRequest(t, sessionClient(t), http.MethodGet, baseURL(server)+"/api/logs", nil, bearer())
	if result.status != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", result.status)
	}
	envelope, _ := result.decoded["error"].(map[string]any)
	if envelope["code"] != "logs_failed" {
		t.Fatalf("error envelope = %#v", result.decoded)
	}
	if strings.Contains(string(result.body), "boom") {
		t.Fatalf("provider error text leaked into the response: %s", result.body)
	}
}
