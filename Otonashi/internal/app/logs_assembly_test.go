package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/control"
)

func fetchControlLogs(t *testing.T, address, token, query string) (int, []byte, http.Header) {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, "http://"+address+"/api/logs"+query, nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := (&http.Client{Timeout: 5 * time.Second}).Do(request)
	if err != nil {
		t.Fatalf("logs request: %v", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return response.StatusCode, body, response.Header
}

func TestControlLogsServesSanitizedRuntimeLogs(t *testing.T) {
	cfg := controlTestConfig(t)
	application, err := NewWith(cfg, Options{DisableBuiltinDebug: true})
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()
	if application.logBuffer == nil {
		t.Fatal("a control-enabled assembly must mount the runtime log ring")
	}
	if err := application.startControlServer(); err != nil {
		t.Fatalf("start control: %v", err)
	}
	address := application.ControlAddr()

	// A deliberately hostile record: a real path, a URL with userinfo and a
	// query code, a credential-shaped key, a real account number and one
	// ordinary business key that must survive.
	application.logger.Warn("probe failed",
		"token", "super-secret",
		"path", `D:\Users\example\data\plugin-state.sqlite`,
		"url", "https://user:pw@example.com/v1/render?code=abc",
		"key", "capoo_love",
		"account", int64(2012345677),
		"latency_ms", 686,
	)

	if status, _, _ := fetchControlLogs(t, address, "", ""); status != http.StatusUnauthorized {
		t.Fatalf("anonymous /api/logs status = %d, want 401", status)
	}

	status, body, header := fetchControlLogs(t, address, cfg.Control.Token, "")
	if status != http.StatusOK {
		t.Fatalf("authenticated status = %d body = %s", status, body)
	}
	if got := header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}

	var response control.LogResponse
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatalf("decode response: %v (body %s)", err, body)
	}
	if response.EffectiveLevel != cfg.Log.Level {
		t.Fatalf("effective level = %q, want %q", response.EffectiveLevel, cfg.Log.Level)
	}
	if response.Capacity == 0 || response.TotalCaptured == 0 || response.LatestSeq == 0 {
		t.Fatalf("ring metadata = %+v", response)
	}

	var probe *control.LogEntry
	for index := range response.Entries {
		if response.Entries[index].Message == "probe failed" {
			probe = &response.Entries[index]
			break
		}
	}
	if probe == nil {
		t.Fatalf("probe record missing from %d entries", len(response.Entries))
	}
	if probe.Level != "WARN" {
		t.Fatalf("probe level = %q", probe.Level)
	}
	if _, err := time.Parse("2006-01-02T15:04:05.000Z07:00", probe.Time); err != nil {
		t.Fatalf("probe time %q: %v", probe.Time, err)
	}
	attrs := map[string]string{}
	for _, attr := range probe.Attrs {
		attrs[attr.Key] = attr.Value
	}
	if attrs["token"] != "***" {
		t.Fatalf("token attr = %q", attrs["token"])
	}
	if attrs["path"] != "[path]/plugin-state.sqlite" {
		t.Fatalf("path attr = %q", attrs["path"])
	}
	if attrs["url"] != "https://***@example.com/v1/render" {
		t.Fatalf("url attr = %q", attrs["url"])
	}
	if attrs["key"] != "capoo_love" {
		t.Fatalf("business key must survive, got %q", attrs["key"])
	}
	if attrs["account"] != "20******77" {
		t.Fatalf("account attr = %q", attrs["account"])
	}
	if attrs["latency_ms"] != "686" {
		t.Fatalf("latency attr = %q", attrs["latency_ms"])
	}
	for _, forbidden := range []string{"super-secret", "operator", "code=abc", "user:pw", "2012345677"} {
		if strings.Contains(string(body), forbidden) {
			t.Fatalf("response leaked %q: %s", forbidden, body)
		}
	}

	// Incremental polling: nothing newer than the current head.
	emptyStatus, emptyBody, _ := fetchControlLogs(t, address, cfg.Control.Token, "?since="+itoa(response.LatestSeq))
	if emptyStatus != http.StatusOK {
		t.Fatalf("since status = %d body = %s", emptyStatus, emptyBody)
	}
	var incremental control.LogResponse
	if err := json.Unmarshal(emptyBody, &incremental); err != nil {
		t.Fatalf("decode incremental: %v", err)
	}
	if len(incremental.Entries) != 0 {
		t.Fatalf("since=latest returned %d entries", len(incremental.Entries))
	}

	// A new record must be visible through the same since cursor.
	application.logger.Error("second probe", "plugin", "stats")
	_, nextBody, _ := fetchControlLogs(t, address, cfg.Control.Token, "?since="+itoa(response.LatestSeq))
	var next control.LogResponse
	if err := json.Unmarshal(nextBody, &next); err != nil {
		t.Fatalf("decode next: %v", err)
	}
	if len(next.Entries) != 1 || next.Entries[0].Message != "second probe" {
		t.Fatalf("incremental entries = %+v", next.Entries)
	}

	// Level filtering and an invalid parameter.
	if _, warnBody, _ := fetchControlLogs(t, address, cfg.Control.Token, "?level=error"); !strings.Contains(string(warnBody), "second probe") {
		t.Fatalf("error filter dropped the error record: %s", warnBody)
	}
	badStatus, _, _ := fetchControlLogs(t, address, cfg.Control.Token, "?limit=0")
	if badStatus != http.StatusBadRequest {
		t.Fatalf("invalid limit status = %d, want 400", badStatus)
	}
}

func TestControlLogsAbsentWhenControlCannotStart(t *testing.T) {
	disabled := controlTestConfig(t)
	disabled.Control.Enabled = false
	application, err := NewWith(disabled, Options{DisableBuiltinDebug: true})
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()
	if application.logBuffer != nil {
		t.Fatal("a control-disabled assembly must not allocate a log ring")
	}
	if _, err := application.controlLogs(context.Background(), control.LogQuery{Level: control.LogLevelAll, Limit: 100}); err == nil {
		t.Fatal("controlLogs must report an error without a ring")
	}

	bench := controlTestConfig(t)
	benchApplication, err := NewWith(bench, Options{DisableBuiltinDebug: true, DisableBuiltinPlugins: true})
	if err != nil {
		t.Fatal(err)
	}
	defer benchApplication.Close()
	if benchApplication.logBuffer != nil {
		t.Fatal("the bench assembly must not allocate a log ring")
	}
	if _, err := benchApplication.controlLogs(context.Background(), control.LogQuery{Level: control.LogLevelAll, Limit: 100}); err == nil {
		t.Fatal("bench controlLogs must report an error without a ring")
	}
}

func itoa(value uint64) string {
	return strconv.FormatUint(value, 10)
}
