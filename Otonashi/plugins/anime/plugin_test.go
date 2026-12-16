package anime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type transport struct {
	calls         atomic.Int32
	status        int
	media         string
	body          string
	contentLength int64
	unknownLength bool
	err           error
}

func (f *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	f.calls.Add(1)
	if req.URL.String() != endpoint || req.Method != http.MethodGet {
		return nil, fmt.Errorf("unexpected request %s %s", req.Method, req.URL.String())
	}
	if _, ok := req.Context().Deadline(); !ok {
		return nil, errors.New("missing request deadline")
	}
	if f.err != nil {
		return nil, f.err
	}
	status := f.status
	if status == 0 {
		status = http.StatusOK
	}
	media := f.media
	if media == "" {
		media = "application/json"
	}
	response := &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {media}},
		Body:       io.NopCloser(strings.NewReader(f.body)),
		Request:    req,
	}
	switch {
	case f.unknownLength:
		response.ContentLength = -1
	case f.contentLength > 0:
		response.ContentLength = f.contentLength
	default:
		response.ContentLength = int64(len(f.body))
	}
	return response, nil
}

const fixture = `[{"weekday":{"id":1},"items":[{"name":"周一"}]},{"weekday":{"id":7},"items":[{"name_cn":"海边小镇","rating":{"score":8.2}},{"name":"星空"}]}]`

func captureDefaultLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buffer bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buffer, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &buffer
}

func TestCalendar(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	p := New().(*plugin)
	f := &transport{media: "application/json; charset=utf-8", body: fixture}
	p.client.Transport = f
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			data, err := p.today(t.Context(), now)
			text := formatText(data)
			if err != nil || !strings.Contains(text, "海边小镇　8.2 分") || !strings.Contains(text, "星空") || strings.Contains(text, "周一") {
				t.Error(text, err)
			}
			if data.Date != "12-13" || data.Weekday != "周日" || data.FullWeekday != "星期日" || data.Total != 2 || len(data.Entries) != 2 {
				t.Errorf("calendarData = %+v", data)
			}
		})
	}
	wg.Wait()
	if f.calls.Load() != 1 {
		t.Fatal("missing coalescing")
	}
	if data, err := p.today(t.Context(), now.Add(29*time.Minute)); err != nil || !strings.Contains(formatText(data), "海边小镇") || f.calls.Load() != 1 {
		t.Fatalf("30-minute success cache miss: %q %v calls=%d", formatText(data), err, f.calls.Load())
	}
	if _, err := p.today(t.Context(), now.Add(31*time.Minute)); err != nil || f.calls.Load() != 2 {
		t.Fatalf("success cache did not expire: %v calls=%d", err, f.calls.Load())
	}
	data, err := p.today(t.Context(), now.Add(24*time.Hour))
	if err != nil || !strings.Contains(formatText(data), "周一") || f.calls.Load() != 3 {
		t.Fatalf("date rollover = %q, %v calls=%d", formatText(data), err, f.calls.Load())
	}
}

func TestFailureKindsAndNegativeCache(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name       string
		build      func() *transport
		kind       string
		wantStatus string
	}{
		{
			name: "timeout",
			build: func() *transport {
				return &transport{err: &url.Error{Op: "Get", URL: endpoint, Err: context.DeadlineExceeded}}
			},
			kind: "timeout",
		},
		{
			name: "network",
			build: func() *transport {
				return &transport{err: errors.New("dial tcp secret-proxy.example:7897: connect: connection refused")}
			},
			kind: "network",
		},
		{
			name:       "http_status",
			build:      func() *transport { return &transport{status: http.StatusServiceUnavailable, body: fixture} },
			kind:       "http_status",
			wantStatus: "status=503",
		},
		{
			name:  "content_type",
			build: func() *transport { return &transport{media: "text/html", body: fixture} },
			kind:  "content_type",
		},
		{
			name:       "body_limit_header",
			build:      func() *transport { return &transport{body: fixture, contentLength: maxBody + 1} },
			kind:       "body_limit",
			wantStatus: "",
		},
		{
			name:  "body_limit_stream",
			build: func() *transport { return &transport{unknownLength: true, body: strings.Repeat(" ", maxBody+1)} },
			kind:  "body_limit",
		},
		{
			name:  "decode",
			build: func() *transport { return &transport{body: "not-json"} },
			kind:  "decode",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			logs := captureDefaultLogs(t)
			p := New().(*plugin)
			f := testCase.build()
			p.client.Transport = f
			if _, err := p.today(t.Context(), now); err == nil {
				t.Fatal("fetch failure returned nil error")
			}
			if f.calls.Load() != 1 {
				t.Fatalf("upstream calls = %d, want 1", f.calls.Load())
			}
			logged := logs.String()
			for _, want := range []string{"plugin=anime", "stage=fetch", "err_kind=" + testCase.kind} {
				if !strings.Contains(logged, want) {
					t.Fatalf("log missing %q: %q", want, logged)
				}
			}
			if testCase.wantStatus != "" && !strings.Contains(logged, testCase.wantStatus) {
				t.Fatalf("log missing %q: %q", testCase.wantStatus, logged)
			}
			for _, secret := range []string{"secret-proxy.example", "127.0.0.1:7897", "connection refused", "http://"} {
				if strings.Contains(logged, secret) {
					t.Fatalf("log leaked raw network detail %q: %q", secret, logged)
				}
			}

			// 30-second negative cache: no upstream call and no new log line.
			lineCount := strings.Count(logged, "\n")
			if _, err := p.today(t.Context(), now.Add(10*time.Second)); err == nil {
				t.Fatal("negative cache returned success")
			}
			if f.calls.Load() != 1 {
				t.Fatalf("upstream calls during negative cache = %d, want 1", f.calls.Load())
			}
			if strings.Count(logs.String(), "\n") != lineCount {
				t.Fatal("cache hit emitted a fetch failure log")
			}
			// After 30 seconds the failure cache expires and a new fetch logs again.
			if _, err := p.today(t.Context(), now.Add(31*time.Second)); err == nil {
				t.Fatal("expired failure cache returned success")
			}
			if f.calls.Load() != 2 {
				t.Fatalf("upstream calls after negative cache expiry = %d, want 2", f.calls.Load())
			}
			if strings.Count(logs.String(), "\n") <= lineCount {
				t.Fatal("second fetch failure did not log")
			}
		})
	}
}

func TestSummaryFiltersUnsafeTitlesAndValidates(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC) // Sunday -> weekday id 7
	longTitle := strings.Repeat("长", 60)
	rawItems := []map[string]any{
		{"name": "中文标题", "name_cn": "正常番剧", "rating": map[string]any{"score": 8.2}},
		{"name": "English Only", "name_cn": "", "rating": map[string]any{}},
		{"name": "控制\x00字符", "name_cn": "", "rating": map[string]any{"score": 8.0}},
		{"name": "双向‮字符", "name_cn": "", "rating": map[string]any{"score": 8.0}},
		{"name": longTitle, "name_cn": "", "rating": map[string]any{"score": 0}},
		{"name": "低分", "name_cn": "", "rating": map[string]any{"score": 11}},
		{"name": "", "name_cn": " ", "rating": map[string]any{"score": 8.0}},
	}
	payload, err := json.Marshal([]map[string]any{{
		"weekday": map[string]any{"id": 7},
		"items":   rawItems,
	}})
	if err != nil {
		t.Fatal(err)
	}
	data, err := parseCalendar(payload, now)
	if err != nil {
		t.Fatal(err)
	}
	if data.Date != "12-13" || data.Weekday != "周日" || data.FullWeekday != "星期日" || data.Total != 4 || len(data.Entries) != 4 {
		t.Fatalf("calendar data = %+v", data)
	}
	if data.Entries[0].Title != "正常番剧" || data.Entries[0].Subtitle != "中文标题" || data.Entries[0].Score != 8.2 {
		t.Fatalf("entry 0 = %+v", data.Entries[0])
	}
	if data.Entries[1].Title != "English Only" || data.Entries[1].Subtitle != "" || data.Entries[1].Score != 0 {
		t.Fatalf("entry 1 = %+v", data.Entries[1])
	}
	if data.Entries[2].Title != strings.Repeat("长", 47)+"…" || data.Entries[3].Title != "低分" || data.Entries[3].Score != 0 {
		t.Fatalf("entries = %+v", data.Entries)
	}
	text := formatText(data)
	for _, want := range []string{"【今日番剧】12-13 · 周日", "· 正常番剧　8.2 分", "· English Only", "· " + strings.Repeat("长", 47) + "…", "· 低分", "来源 · Bangumi 放送日历"} {
		if !strings.Contains(text, want) {
			t.Fatalf("summary missing %q: %s", want, text)
		}
	}
	for _, banned := range []string{"控制", "双向", "低分　", "11.0 分", "\x00", "‮"} {
		if strings.Contains(text, banned) {
			t.Fatalf("summary leaked banned text %q: %s", banned, text)
		}
	}

	// More than 18 usable entries keeps Total complete and Entries bounded.
	manyItems := make([]map[string]any, 0, 20)
	for index := 0; index < 20; index++ {
		manyItems = append(manyItems, map[string]any{"name": fmt.Sprintf("番剧%d", index), "rating": map[string]any{"score": 8.0}})
	}
	manyPayload, err := json.Marshal([]map[string]any{{"weekday": map[string]any{"id": 7}, "items": manyItems}})
	if err != nil {
		t.Fatal(err)
	}
	many, err := parseCalendar(manyPayload, now)
	if err != nil || many.Total != 20 || len(many.Entries) != maxEntries {
		t.Fatalf("20 entries = total %d entries %d err %v", many.Total, len(many.Entries), err)
	}
	if got := cardSummaryText(many); !strings.Contains(got, "共 20 部（展示前 18 部）") {
		t.Fatalf("card summary = %q", got)
	}

	// Empty items array is a valid "nothing today" answer; nil items and
	// invalid-item-only lists are treated as broken payloads.
	emptyArray := `[{"weekday":{"id":7},"items":[]}]`
	if empty, err := parseCalendar([]byte(emptyArray), now); err != nil || empty.Total != 0 || len(empty.Entries) != 0 || !strings.Contains(formatText(empty), "今天暂时没有收录的番剧") {
		t.Fatalf("empty items = %+v, %v", empty, err)
	}
	for _, bad := range []string{
		`not-json`,
		`[{"weekday":{"id":7}}]`,
		`[{"weekday":{"id":7},"items":[{"name":"\u0000"}]}]`,
		`[{"weekday":{"id":1},"items":[]},{"weekday":{"id":2},"items":[]},{"weekday":{"id":3},"items":[]},{"weekday":{"id":4},"items":[]},{"weekday":{"id":5},"items":[]},{"weekday":{"id":6},"items":[]},{"weekday":{"id":7},"items":[]},{"weekday":{"id":7},"items":[]}]`,
	} {
		if _, err := parseCalendar([]byte(bad), now); err == nil {
			t.Fatalf("summary accepted invalid payload %q", bad)
		}
	}
}

type recordingRouter struct {
	sdk.Router
	rules    map[string]sdk.Rule
	handlers map[string]sdk.HandlerFunc
}

func (r *recordingRouter) Rule(rule sdk.Rule, handler sdk.HandlerFunc) error {
	if r.rules == nil {
		r.rules = map[string]sdk.Rule{}
		r.handlers = map[string]sdk.HandlerFunc{}
	}
	r.rules[rule.ID] = rule
	r.handlers[rule.ID] = handler
	return nil
}

type recordingSender struct {
	messages []sdk.Outgoing
}

func (s *recordingSender) SendMessage(_ context.Context, m sdk.Outgoing) (sdk.SendResult, error) {
	s.messages = append(s.messages, m)
	return sdk.SendResult{MessageID: 1}, nil
}
func (*recordingSender) DeleteMessage(context.Context, int64) error { return nil }

type staticView struct{ raw json.RawMessage }

func (staticView) Revision() uint64 { return 1 }
func (v staticView) Get(key string) (json.RawMessage, bool) {
	if key == "enabled" {
		return v.raw, true
	}
	return nil, false
}

func allWeekdaysFixture() string {
	days := make([]map[string]any, 0, 7)
	for id := 1; id <= 7; id++ {
		days = append(days, map[string]any{
			"weekday": map[string]any{"id": id},
			"items": []map[string]any{{
				"name": "通用番剧", "name_cn": "通用番剧", "rating": map[string]any{"score": 8.0},
			}},
		})
	}
	payload, _ := json.Marshal(days)
	return string(payload)
}

func TestEnabledFalseAndMalformedSwitch(t *testing.T) {
	router := &recordingRouter{}
	p := New().(*plugin)
	if err := p.Register(router); err != nil {
		t.Fatal(err)
	}
	f := &transport{body: allWeekdaysFixture()}
	p.client.Transport = f
	sender := &recordingSender{}
	event := func() *sdk.Event {
		return &sdk.Event{UserID: 20, GroupID: 100, Message: []sdk.Segment{sdk.Text("#今日番剧")}}
	}

	disabled := &sdk.Context{Sender: sender, Event: event(), Config: staticView{raw: json.RawMessage("false")}}
	result, err := router.handlers["anime.today"](t.Context(), disabled)
	if err != nil || result != sdk.Next {
		t.Fatalf("disabled handler = %v, %v; want Next, nil", result, err)
	}
	if f.calls.Load() != 0 || len(sender.messages) != 0 {
		t.Fatalf("disabled plugin fetched=%d replies=%d", f.calls.Load(), len(sender.messages))
	}

	// A malformed enabled value follows the documented default (enabled).
	malformed := &sdk.Context{Sender: sender, Event: event(), Config: staticView{raw: json.RawMessage("not-json")}}
	result, err = router.handlers["anime.today"](t.Context(), malformed)
	if err != nil || result != sdk.Stop {
		t.Fatalf("malformed-enabled handler = %v, %v; want Stop, nil", result, err)
	}
	if f.calls.Load() != 1 || len(sender.messages) != 1 {
		t.Fatalf("malformed-enabled plugin fetched=%d replies=%d", f.calls.Load(), len(sender.messages))
	}
	if len(sender.messages[0].Message) == 0 || !strings.Contains(sender.messages[0].Message[0].Data["text"].(string), "【今日番剧】") {
		t.Fatalf("reply = %+v", sender.messages[0])
	}
}
