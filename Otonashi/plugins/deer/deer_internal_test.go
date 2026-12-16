package deer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestDeerLockSetReleasesAndRemovesEntries(t *testing.T) {
	var locks deerLockSet
	release := locks.lock("account:month")
	locks.mu.Lock()
	entry := locks.entries["account:month"]
	locks.mu.Unlock()
	if entry == nil {
		t.Fatal("missing lock entry")
	}
	if entry.mu.TryLock() {
		entry.mu.Unlock()
		t.Fatal("an acquired month lock allowed a second acquisition")
	}
	release()
	if !entry.mu.TryLock() {
		t.Fatal("month lock remained locked after release")
	}
	entry.mu.Unlock()
	for index := 0; index < 16; index++ {
		release := locks.lock(fmt.Sprintf("temporary:%d", index))
		release()
	}
	locks.mu.Lock()
	defer locks.mu.Unlock()
	if len(locks.entries) != 0 {
		t.Fatalf("lock entries accumulated = %d", len(locks.entries))
	}
}

func TestDeerCountLabel(t *testing.T) {
	cases := []struct {
		count   int64
		display string
		marked  bool
	}{
		{0, "", false},
		{1, "✓", true},
		{2, "x2", true},
		{99, "x99", true},
		{100, "x99+", true},
		{1000, "x99+", true},
	}
	for _, test := range cases {
		display, marked := deerCountLabel(test.count)
		if display != test.display || marked != test.marked {
			t.Fatalf("deerCountLabel(%d) = %q,%v want %q,%v", test.count, display, marked, test.display, test.marked)
		}
	}
}

func TestDeerCalendarCoversFourFiveSixWeeks(t *testing.T) {
	cases := []struct {
		month string
		weeks int
		// firstDayColumn is the Monday-first column of the 1st.
		firstDayColumn int
	}{
		{"2021-02", 4, 0}, // Monday start, 28 days.
		{"2026-02", 5, 6}, // Sunday start.
		{"2028-02", 5, 1}, // Leap February, Tuesday start.
		{"2026-08", 6, 5}, // Saturday start with 31 days.
	}
	for _, test := range cases {
		view := deerView{Month: test.month, Days: map[int]int64{}, Today: 1}
		data := deerCalendarDataOf(view, "状态")
		if len(data.Weeks) != test.weeks {
			t.Fatalf("%s week count = %d, want %d", test.month, len(data.Weeks), test.weeks)
		}
		first := -1
		for column, cell := range data.Weeks[0].Cells {
			if !cell.Empty && cell.Day == 1 {
				first = column
				break
			}
		}
		if first != test.firstDayColumn {
			t.Fatalf("%s first day column = %d, want %d", test.month, first, test.firstDayColumn)
		}
		if data.Height != deerCalendarHeight(test.weeks) {
			t.Fatalf("%s height = %d, want %d", test.month, data.Height, deerCalendarHeight(test.weeks))
		}
	}
}

func TestDeerCalendarCountsAndToday(t *testing.T) {
	view := deerView{
		Month:   "2026-11",
		Days:    map[int]int64{1: 0, 2: 1, 3: 2, 4: 99, 5: 100},
		Today:   16,
		Total:   202,
		Counted: 4,
	}
	data := deerCalendarDataOf(view, "今天第 1 次")
	seen := map[int]deerCell{}
	for _, week := range data.Weeks {
		for _, cell := range week.Cells {
			if !cell.Empty {
				seen[cell.Day] = cell
			}
		}
	}
	if cell := seen[2]; cell.Display != "✓" || !cell.Counted {
		t.Fatalf("day 2 cell = %+v", cell)
	}
	if cell := seen[3]; cell.Display != "x2" {
		t.Fatalf("day 3 cell = %+v", cell)
	}
	if cell := seen[4]; cell.Display != "x99" {
		t.Fatalf("day 4 cell = %+v", cell)
	}
	if cell := seen[5]; cell.Display != "x99+" {
		t.Fatalf("day 5 cell = %+v", cell)
	}
	if cell := seen[1]; cell.Counted {
		t.Fatalf("zero-count day 1 was marked: %+v", cell)
	}
	if cell := seen[16]; !cell.Today {
		t.Fatalf("day 16 is not marked today: %+v", cell)
	}
	if data.Summary != "本月合计 202 次 · 有记录 4 天" {
		t.Fatalf("summary = %q", data.Summary)
	}
}

func TestDeerDisplayNameTruncatesLongCards(t *testing.T) {
	long := strings.Repeat("超长群名片", 8)
	display, longName := deerDisplayName(long)
	if !longName {
		t.Fatal("long name did not use the compact style")
	}
	if runes := []rune(display); len(runes) != deerNameLimit {
		t.Fatalf("truncated name runes = %d, want %d", len(runes), deerNameLimit)
	}
	if !strings.HasSuffix(display, "…") {
		t.Fatalf("truncated name = %q", display)
	}
	if plain, longName := deerDisplayName("小满"); plain != "小满" || longName {
		t.Fatalf("plain name = %q long=%v", plain, longName)
	}
	if empty, _ := deerDisplayName("   "); empty != "未知用户" {
		t.Fatalf("empty name = %q", empty)
	}
}

func TestDeerTemplateEscapesUserText(t *testing.T) {
	view := deerView{Month: "2026-11", Days: map[int]int64{1: 1}, Today: 16, Total: 1, Counted: 1}
	data := deerCalendarDataOf(view, `<b>状态</b>`)
	data.Name = `<script>alert("x")</script>&`
	html, err := sdk.RenderHTMLTemplate("deer.calendar.card", deerCalendarTemplate, data)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(html, "<script>") {
		t.Fatal("template emitted a raw script tag")
	}
	if !strings.Contains(html, "&lt;script&gt;") {
		t.Fatalf("escaped script text missing: %s", html)
	}
	if !strings.Contains(html, `id="ready"`) {
		t.Fatal("card has no ready node")
	}
	if !strings.Contains(html, "2026-11 鹿月历") {
		t.Fatal("card title does not contain the month")
	}
}

func TestDeerGlassCardTemplates(t *testing.T) {
	templates := map[string]string{
		"calendar": deerCalendarTemplate,
		"friends":  deerFriendsTemplate,
		"board":    deerBoardTemplate,
	}
	for name, text := range templates {
		for _, want := range []string{
			"{{.PosterCSS}}", ".backdrop{background-image:linear-gradient(160deg", `class="backdrop{{if not .BackgroundURI}} fallback{{end}}"`,
			".container{height:calc(100vh - 48px)}", ".footer{margin-top:14px}", "OTONASHI · 音无", `id="ready"`,
			"#242e64", "#3b4b96",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("%s template misses %q", name, want)
			}
		}
	}
	for _, want := range []string{
		`grid-template-columns:repeat(7,1fr)`, `<div class="stats">`, `<div class="stat"><b>{{.Total}}</b>`,
		`<div class="stat"><b>{{.Counted}}</b>`, `<div class="stat"><b>{{.Month}}</b>`,
		".cell.today", ".count.one", "box-shadow:0 0 12px", ".name.name-long{font-size:12px",
	} {
		if !strings.Contains(deerCalendarTemplate, want) {
			t.Errorf("calendar template misses %q", want)
		}
	}
	for _, want := range []string{".rank.top1", "#F6C9D9", "#D9AE68", ".rank.top2", "#E4E7F3", ".rank.top3", "#9B82C8", "border-radius:50%"} {
		if !strings.Contains(deerBoardTemplate, want) {
			t.Errorf("board template misses medal style %q", want)
		}
	}
}

type deerOriginHigherPriorityArbiter struct{}

func (deerOriginHigherPriorityArbiter) ClaimsText(string) bool           { return false }
func (deerOriginHigherPriorityArbiter) ClaimsLiteral(string) bool        { return false }
func (deerOriginHigherPriorityArbiter) ClaimsHigherPriority(string) bool { return true }

func TestDeerOriginDoesNotUseBusinessCommandPriorityYield(t *testing.T) {
	plugin := New(Options{}).(*deerPlugin)
	store := deerTestStore{}
	ctx, sender, _ := deerUnitContext(store, &sdk.Event{
		SelfID: 10, MessageID: 991, MessageType: "group", GroupID: 100, UserID: 20,
		Message: []sdk.Segment{sdk.Text("#查看原图")},
	})
	ctx.Commands = deerOriginHigherPriorityArbiter{}
	result, err := plugin.handleOrigin(context.Background(), ctx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("origin result=%v err=%v", result, err)
	}
	if got := sender.last(); got != pluginkit.OriginNoReplyText {
		t.Fatalf("origin reply = %q, want %q", got, pluginkit.OriginNoReplyText)
	}
}

func TestDeerParseDayArgument(t *testing.T) {
	if day, has, err := deerParseDayArgument("", 16); has || err != nil || day != 0 {
		t.Fatalf("empty argument = %d,%v,%v", day, has, err)
	}
	if _, has, err := deerParseDayArgument("0", 16); !has || err != errDeerDayZero {
		t.Fatalf("zero argument = %v,%v", has, err)
	}
	if _, has, err := deerParseDayArgument("17", 16); !has || err != errDeerDayFuture {
		t.Fatalf("future argument = %v,%v", has, err)
	}
	if _, has, err := deerParseDayArgument("99999999999999999999", 16); !has || err != errDeerDayInvalid {
		t.Fatalf("overflow argument = %v,%v", has, err)
	}
	if day, has, err := deerParseDayArgument("07", 16); !has || err != nil || day != 7 {
		t.Fatalf("leading zero argument = %d,%v,%v", day, has, err)
	}
}

func TestDeerUserTotalRejectsOverflow(t *testing.T) {
	total, err := deerUserTotal(map[string]int64{"1": math.MaxInt64, "2": 1})
	if err == nil || total != 0 {
		t.Fatalf("overflow total = %d,%v", total, err)
	}
	total, err = deerUserTotal(map[string]int64{"1": 3, "2": 4})
	if err != nil || total != 7 {
		t.Fatalf("plain total = %d,%v", total, err)
	}
}

func TestDeerLoadMonthRejectsCorruptValues(t *testing.T) {
	valid := `{"version":1,"month":"2026-11","users":{"20":{"days":{"16":2}}}}`
	corrupt := []string{
		`{`,
		`{"version":2,"month":"2026-11","users":{}}`,
		`{"version":1,"month":"2026-12","users":{}}`,
		`{"version":1,"month":"2026-11","users":{"oops":{"days":{}}}}`,
		`{"version":1,"month":"2026-11","users":{"20":{"days":{"31":1}}}}`,
		`{"version":1,"month":"2026-11","users":{"20":{"days":{"0":1}}}}`,
		`{"version":1,"month":"2026-11","users":{"20":{"days":{"16":-1}}}}`,
	}
	for index, raw := range corrupt {
		store := deerTestStore{"deer:month:10:2026-11": []byte(raw)}
		_, _, found, err := deerLoadMonth(context.Background(), store, "deer:month:10:2026-11", "2026-11")
		if !found || err == nil || !strings.Contains(err.Error(), "corrupt") {
			t.Fatalf("case %d: found=%v err=%v", index, found, err)
		}
	}
	store := deerTestStore{"deer:month:10:2026-11": []byte(valid)}
	record, _, found, err := deerLoadMonth(context.Background(), store, "deer:month:10:2026-11", "2026-11")
	if err != nil || !found || record.Users["20"].Days["16"] != 2 {
		t.Fatalf("valid record = %+v found=%v err=%v", record, found, err)
	}
	store = deerTestStore{}
	_, _, found, err = deerLoadMonth(context.Background(), store, "deer:month:10:2026-11", "2026-11")
	if err != nil || found {
		t.Fatalf("missing record = found=%v err=%v", found, err)
	}
}

func TestDeerCalendarTextListsNonZeroDays(t *testing.T) {
	view := deerView{Month: "2026-11", Days: map[int]int64{2: 1, 5: 3, 6: 0}, Today: 16, Total: 4, Counted: 2}
	data := deerCalendarDataOf(view, "今天第 1 次")
	text := deerCalendarText(data, "渲染图片超过 8 MiB，已改为文字结果。")
	for _, want := range []string{"【鹿月历】2026-11", "状态：今天第 1 次", "本月合计：4 次（有记录 2 天）", "2 日 ×1", "5 日 ×3", "渲染图片超过 8 MiB"} {
		if !strings.Contains(text, want) {
			t.Fatalf("calendar text missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "6 日") {
		t.Fatalf("zero day leaked into the record list:\n%s", text)
	}
}

func TestDeerMonthRecordJSONStaysQuoted(t *testing.T) {
	record := deerEmptyMonth("2026-11")
	days, _ := deerEnsureUser(&record, 20)
	days["16"] = 2
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	users, _ := decoded["users"].(map[string]any)
	if _, ok := users["20"]; !ok {
		t.Fatalf("user key is not decimal text: %s", raw)
	}
}

// deerTestStore is a minimal KVStore used by the loader tests.
type deerTestStore map[string][]byte

func (s deerTestStore) Get(_ context.Context, key string) ([]byte, error) {
	value, ok := s[key]
	if !ok {
		return nil, sdk.ErrKeyNotFound
	}
	return append([]byte(nil), value...), nil
}

func (s deerTestStore) Set(_ context.Context, key string, value []byte, _ time.Duration) error {
	s[key] = append([]byte(nil), value...)
	return nil
}

func (s deerTestStore) Delete(_ context.Context, key string) error {
	delete(s, key)
	return nil
}

func (s deerTestStore) SetNX(_ context.Context, key string, value []byte, _ time.Duration) (bool, error) {
	if _, ok := s[key]; ok {
		return false, nil
	}
	s[key] = append([]byte(nil), value...)
	return true, nil
}

func (s deerTestStore) CompareAndSwap(_ context.Context, key string, expectedOld, newValue []byte, _ time.Duration) (bool, error) {
	current, ok := s[key]
	if expectedOld == nil {
		if ok {
			return false, nil
		}
	} else if !ok || !bytes.Equal(current, expectedOld) {
		return false, nil
	}
	s[key] = append([]byte(nil), newValue...)
	return true, nil
}

// deerUnitSender captures text replies of direct handler calls.
type deerUnitSender struct {
	mu    sync.Mutex
	texts []string
}

func (s *deerUnitSender) SendMessage(_ context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, segment := range outgoing.Message {
		if segment.Type != "text" {
			continue
		}
		if value, ok := segment.Data["text"].(string); ok {
			s.texts = append(s.texts, value)
		}
	}
	return sdk.SendResult{MessageID: int64(len(s.texts))}, nil
}

func (s *deerUnitSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *deerUnitSender) last() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.texts) == 0 {
		return ""
	}
	return s.texts[len(s.texts)-1]
}

type deerUnitRenderer struct {
	mu       sync.Mutex
	requests []sdk.RenderRequest
}

func (r *deerUnitRenderer) Render(context.Context, sdk.RenderRequest) (sdk.RenderImage, error) {
	return sdk.RenderImage{}, sdk.ErrRenderUnavailable
}

func (r *deerUnitRenderer) RenderWithFallback(_ context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	r.mu.Lock()
	r.requests = append(r.requests, request)
	r.mu.Unlock()
	return sdk.RenderOutcome{Text: "渲染暂不可用", Err: sdk.ErrRenderUnavailable}
}

func (r *deerUnitRenderer) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.requests)
}

func (r *deerUnitRenderer) lastHTML() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.requests) == 0 {
		return ""
	}
	return r.requests[len(r.requests)-1].HTML
}

type deerStepClock struct {
	times []time.Time
	calls int
}

func (c *deerStepClock) Now() time.Time {
	index := c.calls
	c.calls++
	if index >= len(c.times) {
		return c.times[len(c.times)-1]
	}
	return c.times[index]
}

type deerUnitQuerier struct {
	members []sdk.GroupMemberInfo
	listErr error
}

func (q deerUnitQuerier) GetLoginInfo(context.Context) (sdk.LoginInfo, error) {
	return sdk.LoginInfo{UserID: 10}, nil
}

func (q deerUnitQuerier) GetMessage(context.Context, int64) (sdk.MessageRecord, error) {
	return sdk.MessageRecord{}, errors.New("not used")
}

func (q deerUnitQuerier) GetGroupMemberInfo(_ context.Context, groupID, userID int64) (sdk.GroupMemberInfo, error) {
	for _, member := range q.members {
		if member.UserID == userID {
			member.GroupID = groupID
			return member, nil
		}
	}
	return sdk.GroupMemberInfo{}, errors.New("member not found")
}

func (q deerUnitQuerier) GetGroupMemberList(_ context.Context, groupID int64) ([]sdk.GroupMemberInfo, error) {
	if q.listErr != nil {
		return nil, q.listErr
	}
	out := make([]sdk.GroupMemberInfo, 0, len(q.members))
	for _, member := range q.members {
		member.GroupID = groupID
		out = append(out, member)
	}
	return out, nil
}

func deerUnitContext(store sdk.KVStore, evt *sdk.Event) (*sdk.Context, *deerUnitSender, *deerUnitRenderer) {
	sender := &deerUnitSender{}
	renderer := &deerUnitRenderer{}
	return &sdk.Context{
		Event:   evt,
		Runtime: sdk.RuntimeContext{AccountID: 10},
		Store:   store,
		Sender:  sender,
		Render:  renderer,
	}, sender, renderer
}

// TestDeerCommandUsesSingleTimeSnapshot pins one command to one clock read.
// The second clock value is deliberately on the next day/month/year so a second
// read would persist the day into an invalid or different month.
func TestDeerCommandUsesSingleTimeSnapshot(t *testing.T) {
	base := time.Date(2026, 1, 31, 23, 59, 59, 0, time.Local)
	cases := []struct {
		name       string
		first      time.Time
		second     time.Time
		text       string
		keyMonth   string
		dayKey     string
		wantCount  int64
		wantCalls  int
		wantRender string
	}{
		{"makeup_cross_month", base, time.Date(2026, 2, 1, 0, 0, 0, 0, time.Local), "补鹿31", "2026-01", "31", 1, 1, ""},
		{"makeup_cross_year", time.Date(2026, 12, 31, 23, 59, 59, 0, time.Local), time.Date(2027, 1, 1, 0, 0, 0, 0, time.Local), "补鹿31", "2026-12", "31", 1, 1, ""},
		{"makeup_leap_day", time.Date(2028, 2, 29, 23, 59, 59, 0, time.Local), time.Date(2028, 3, 1, 0, 0, 0, 0, time.Local), "补鹿29", "2028-02", "29", 1, 1, ""},
		{"makeup_non_leap", time.Date(2027, 2, 28, 23, 59, 59, 0, time.Local), time.Date(2027, 3, 1, 0, 0, 0, 0, time.Local), "补鹿28", "2027-02", "28", 1, 1, ""},
		{"today_cross_month", base, time.Date(2026, 2, 1, 0, 0, 0, 0, time.Local), "鹿", "2026-01", "31", 1, 1, ""},
		{"today_cross_year", time.Date(2026, 12, 31, 23, 59, 59, 0, time.Local), time.Date(2027, 1, 1, 0, 0, 0, 0, time.Local), "鹿", "2026-12", "31", 1, 1, ""},
		{"withdraw_cross_day", base, time.Date(2026, 2, 1, 0, 0, 0, 0, time.Local), "戒鹿", "2026-01", "31", 0, 1, ""},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			store := deerTestStore{}
			clock := &deerStepClock{times: []time.Time{test.first, test.second}}
			plugin := New(Options{Now: clock.Now}).(*deerPlugin)
			ctx, _, _ := deerUnitContext(store, &sdk.Event{
				MessageType: "private",
				UserID:      20,
				Message:     []sdk.Segment{sdk.Text(test.text)},
			})
			var err error
			switch test.text {
			case "鹿":
				_, err = plugin.handleToday(context.Background(), ctx)
			case "戒鹿":
				_, err = plugin.handleWithdraw(context.Background(), ctx)
			default:
				_, err = plugin.handleMakeup(context.Background(), ctx)
			}
			if err != nil {
				t.Fatalf("handler error = %v", err)
			}
			if clock.calls != test.wantCalls {
				t.Fatalf("clock reads = %d, want %d", clock.calls, test.wantCalls)
			}
			key := "deer:month:10:" + test.keyMonth
			record, _, found, loadErr := deerLoadMonth(context.Background(), store, key, test.keyMonth)
			if loadErr != nil || !found {
				t.Fatalf("persisted month load = found=%v err=%v raw=%s", found, loadErr, store[key])
			}
			if got := record.Users["20"].Days[test.dayKey]; got != test.wantCount {
				t.Fatalf("day %s count = %d, want %d (raw=%s)", test.dayKey, got, test.wantCount, store[key])
			}
			nextKey := "deer:month:10:2026-02"
			if test.keyMonth != "2026-02" {
				if _, found := store[nextKey]; found {
					t.Fatalf("command also wrote next month: %s", store[nextKey])
				}
			}
		})
	}
}

func TestDeerHelpUsesSingleTimeSnapshotAndReleasesLocks(t *testing.T) {
	first := time.Date(2026, 1, 31, 23, 59, 59, 0, time.Local)
	second := time.Date(2026, 2, 1, 0, 0, 0, 0, time.Local)
	store := deerTestStore{
		"deer:friends:10:20": []byte(`{"version":1,"owner":20,"trusted":[30]}`),
	}
	clock := &deerStepClock{times: []time.Time{first, second}}
	plugin := New(Options{Now: clock.Now}).(*deerPlugin)
	ctx, _, _ := deerUnitContext(store, &sdk.Event{
		MessageType: "private", UserID: 30, Message: []sdk.Segment{sdk.Text("帮鹿20")},
	})
	if _, err := plugin.handleHelp(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if clock.calls != 1 {
		t.Fatalf("help clock reads = %d, want 1", clock.calls)
	}
	record, _, found, err := deerLoadMonth(context.Background(), store, "deer:month:10:2026-01", "2026-01")
	if err != nil || !found {
		t.Fatalf("help month load = found=%v err=%v raw=%s", found, err, store["deer:month:10:2026-01"])
	}
	if got := record.Users["20"].Days["31"]; got != 1 {
		t.Fatalf("help day 31 count = %d, want 1", got)
	}
	if _, found := store["deer:month:10:2026-02"]; found {
		t.Fatal("help wrote the next month")
	}
	plugin.locks.mu.Lock()
	defer plugin.locks.mu.Unlock()
	if len(plugin.locks.entries) != 0 {
		t.Fatalf("help left %d lock entries", len(plugin.locks.entries))
	}
}

func TestDeerViewAndBoardUseSingleTimeSnapshot(t *testing.T) {
	stampFirst := time.Date(2026, 1, 31, 23, 59, 59, 0, time.Local)
	stampSecond := time.Date(2026, 2, 1, 0, 0, 0, 0, time.Local)

	viewStore := deerTestStore{"deer:month:10:2026-01": []byte(`{"version":1,"month":"2026-01","users":{"20":{"days":{"1":1}}}}`)}
	viewClock := &deerStepClock{times: []time.Time{stampFirst, stampSecond}}
	viewPlugin := New(Options{Now: viewClock.Now}).(*deerPlugin)
	viewCtx, _, viewRenderer := deerUnitContext(viewStore, &sdk.Event{
		MessageType: "private", UserID: 20, Message: []sdk.Segment{sdk.Text("看鹿")},
	})
	if _, err := viewPlugin.handleView(context.Background(), viewCtx); err != nil {
		t.Fatal(err)
	}
	if viewClock.calls != 1 {
		t.Fatalf("view clock reads = %d, want 1", viewClock.calls)
	}
	if !strings.Contains(viewRenderer.lastHTML(), "2026-01 鹿月历") {
		t.Fatal("view did not use the snapshot month")
	}

	boardStore := deerTestStore{"deer:month:10:2026-01": []byte(`{"version":1,"month":"2026-01","users":{"20":{"days":{"1":1}}}}`)}
	boardClock := &deerStepClock{times: []time.Time{stampFirst, stampSecond}}
	boardPlugin := New(Options{Now: boardClock.Now}).(*deerPlugin)
	boardCtx, _, boardRenderer := deerUnitContext(boardStore, &sdk.Event{
		MessageType: "group", UserID: 20, GroupID: 100, Message: []sdk.Segment{sdk.Text("鹿榜")},
	})
	boardCtx.Query = deerUnitQuerier{members: []sdk.GroupMemberInfo{{UserID: 20, Card: "名片20"}}}
	if _, err := boardPlugin.handleLeaderboard(context.Background(), boardCtx); err != nil {
		t.Fatal(err)
	}
	if boardClock.calls != 1 {
		t.Fatalf("board clock reads = %d, want 1", boardClock.calls)
	}
	if !strings.Contains(boardRenderer.lastHTML(), "2026-01 鹿榜") {
		t.Fatal("board did not use the snapshot month")
	}
}

func TestDeerLoadMonthStrictShapes(t *testing.T) {
	corrupt := map[string]string{
		"day_alias":          `{"version":1,"month":"2026-11","users":{"20":{"days":{"1":2,"01":3}}}}`,
		"duplicate_day_key":  `{"version":1,"month":"2026-11","users":{"20":{"days":{"1":2,"1":3}}}}`,
		"duplicate_user_key": `{"version":1,"month":"2026-11","users":{"20":{"days":{}},"20":{"days":{"1":1}}}}`,
		"duplicate_top_key":  `{"version":1,"version":1,"month":"2026-11","users":{}}`,
		"user_alias":         `{"version":1,"month":"2026-11","users":{"020":{"days":{"1":2}}}}`,
		"user_plus":          `{"version":1,"month":"2026-11","users":{"+20":{"days":{"1":2}}}}`,
		"users_missing":      `{"version":1,"month":"2026-11"}`,
		"users_null":         `{"version":1,"month":"2026-11","users":null}`,
		"days_missing":       `{"version":1,"month":"2026-11","users":{"20":{}}}`,
		"days_null":          `{"version":1,"month":"2026-11","users":{"20":{"days":null}}}`,
		"count_null":         `{"version":1,"month":"2026-11","users":{"20":{"days":{"1":null}}}}`,
		"count_string":       `{"version":1,"month":"2026-11","users":{"20":{"days":{"1":"2"}}}}`,
		"count_float":        `{"version":1,"month":"2026-11","users":{"20":{"days":{"1":2.0}}}}`,
		"count_exponent":     `{"version":1,"month":"2026-11","users":{"20":{"days":{"1":1e2}}}}`,
		"day_float":          `{"version":1,"month":"2026-11","users":{"20":{"days":{"1.0":2}}}}`,
		"version_float":      `{"version":1.0,"month":"2026-11","users":{}}`,
		"month_number":       `{"version":1,"month":11,"users":{}}`,
		"trailing_value":     `{"version":1,"month":"2026-11","users":{}} {}`,
	}
	for name, raw := range corrupt {
		t.Run(name, func(t *testing.T) {
			store := deerTestStore{"deer:month:10:2026-11": []byte(raw)}
			_, _, found, err := deerLoadMonth(context.Background(), store, "deer:month:10:2026-11", "2026-11")
			if !found || err == nil || !strings.Contains(err.Error(), "corrupt") {
				t.Fatalf("invalid record accepted: found=%v err=%v", found, err)
			}
			if string(store["deer:month:10:2026-11"]) != raw {
				t.Fatal("loader mutated the stored bytes")
			}

			plugin := New(Options{Now: func() time.Time {
				return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)
			}}).(*deerPlugin)
			ctx, sender, renderer := deerUnitContext(store, &sdk.Event{
				MessageType: "private", UserID: 20, Message: []sdk.Segment{sdk.Text("鹿")},
			})
			if _, err := plugin.handleToday(context.Background(), ctx); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(sender.last(), "本月记录损坏") {
				t.Fatalf("corrupt write reply = %q", sender.last())
			}
			if renderer.count() != 0 {
				t.Fatalf("corrupt record still rendered %d cards", renderer.count())
			}
			if string(store["deer:month:10:2026-11"]) != raw {
				t.Fatal("handler overwrote a corrupt record")
			}
		})
	}

	valid := map[string]string{
		"empty_users": `{"version":1,"month":"2026-11","users":{}}`,
		"empty_days":  `{"version":1,"month":"2026-11","users":{"20":{"days":{}}}}`,
		"normal":      `{"version":1,"month":"2026-11","users":{"20":{"days":{"1":2,"16":0}}}}`,
	}
	for name, raw := range valid {
		t.Run(name, func(t *testing.T) {
			store := deerTestStore{"deer:month:10:2026-11": []byte(raw)}
			record, _, found, err := deerLoadMonth(context.Background(), store, "deer:month:10:2026-11", "2026-11")
			if err != nil || !found || record.Users == nil {
				t.Fatalf("valid record rejected: found=%v err=%v", found, err)
			}
		})
	}
}

func TestDeerMonthOverflowRejectedBeforeWrite(t *testing.T) {
	const key = "deer:month:10:2026-11"
	cases := []struct {
		name string
		raw  string
		text string
		want string
	}{
		{
			name: "today_month_total",
			raw:  `{"version":1,"month":"2026-11","users":{"20":{"days":{"1":9223372036854775807}}}}`,
			text: "鹿",
			want: "本月合计将超出可表示范围",
		},
		{
			name: "makeup_month_total",
			raw:  `{"version":1,"month":"2026-11","users":{"20":{"days":{"1":9223372036854775807}}}}`,
			text: "补鹿2",
			want: "本月合计将超出可表示范围",
		},
		{
			name: "today_day_limit",
			raw:  `{"version":1,"month":"2026-11","users":{"20":{"days":{"16":9223372036854775807}}}}`,
			text: "鹿",
			want: "这一天的次数已达上限",
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			store := deerTestStore{key: []byte(test.raw)}
			plugin := New(Options{Now: func() time.Time {
				return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)
			}}).(*deerPlugin)
			ctx, sender, renderer := deerUnitContext(store, &sdk.Event{
				MessageType: "private", UserID: 20, Message: []sdk.Segment{sdk.Text(test.text)},
			})
			var err error
			if test.text == "鹿" {
				_, err = plugin.handleToday(context.Background(), ctx)
			} else {
				_, err = plugin.handleMakeup(context.Background(), ctx)
			}
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(sender.last(), test.want) {
				t.Fatalf("overflow reply = %q, want %q", sender.last(), test.want)
			}
			if renderer.count() != 0 {
				t.Fatalf("overflow rejection rendered %d cards", renderer.count())
			}
			if string(store[key]) != test.raw {
				t.Fatalf("overflowing command wrote storage: %s", store[key])
			}
		})
	}
}

func TestDeerMonthTotalExactlyMaxIsAllowed(t *testing.T) {
	const (
		key = "deer:month:10:2026-11"
		raw = `{"version":1,"month":"2026-11","users":{"20":{"days":{"1":9223372036854775806}}}}`
	)
	store := deerTestStore{key: []byte(raw)}
	plugin := New(Options{Now: func() time.Time {
		return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)
	}}).(*deerPlugin)
	ctx, sender, _ := deerUnitContext(store, &sdk.Event{
		MessageType: "private", UserID: 20, Message: []sdk.Segment{sdk.Text("鹿")},
	})
	if _, err := plugin.handleToday(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sender.last(), "上限") || strings.Contains(sender.last(), "损坏") {
		t.Fatalf("total MaxInt64 was rejected: %s", sender.last())
	}
	record, _, _, err := deerLoadMonth(context.Background(), store, key, "2026-11")
	if err != nil {
		t.Fatal(err)
	}
	if got := record.Users["20"].Days["16"]; got != 1 {
		t.Fatalf("day 16 = %d, want 1", got)
	}
	total, err := deerUserTotal(record.Users["20"].Days)
	if err != nil || total != math.MaxInt64 {
		t.Fatalf("total = %d, err=%v, want MaxInt64", total, err)
	}
}

func TestDeerAtTargetsExactIntegers(t *testing.T) {
	accepted := []struct {
		name  string
		value any
		want  int64
	}{
		{"string", "23", 23},
		{"string_leading_zero", "0023", 23},
		{"int", 23, 23},
		{"int32", int32(23), 23},
		{"int64", int64(23), 23},
		{"uint32", uint32(23), 23},
		{"float_integral", float64(23), 23},
		{"json_number", json.Number("23"), 23},
		{"json_number_exponent", json.Number("1e2"), 100},
	}
	for _, test := range accepted {
		t.Run(test.name, func(t *testing.T) {
			ids, err := deerAtTargets(&sdk.Event{Message: []sdk.Segment{{Type: "at", Data: map[string]any{"qq": test.value}}}})
			if err != nil || len(ids) != 1 || ids[0] != test.want {
				t.Fatalf("target = %v, err=%v, want [%d]", ids, err, test.want)
			}
		})
	}

	rejected := map[string]any{
		"fraction":          float64(23.5),
		"nan":               math.NaN(),
		"positive_infinity": math.Inf(1),
		"negative_infinity": math.Inf(-1),
		"float_overflow":    float64(1 << 63),
		"float_inexact":     float64(1<<53 + 2),
		"json_fraction":     json.Number("23.5"),
		"json_overflow":     json.Number("999999999999999999999999"),
		"string_fraction":   "23.5",
		"string_text":       "abc",
		"zero":              "0",
		"negative":          "-1",
		"nil":               nil,
		"bool":              true,
		"object":            map[string]any{"qq": 23},
	}
	for name, value := range rejected {
		t.Run(name, func(t *testing.T) {
			if ids, err := deerAtTargets(&sdk.Event{Message: []sdk.Segment{{Type: "at", Data: map[string]any{"qq": value}}}}); err == nil {
				t.Fatalf("invalid target accepted as %v", ids)
			}
		})
	}

	event := &sdk.Event{Message: []sdk.Segment{
		{Type: "at", Data: map[string]any{"qq": "23"}},
		{Type: "at", Data: map[string]any{"qq": float64(23)}},
		{Type: "at", Data: map[string]any{"qq": int64(24)}},
	}}
	ids, err := deerAtTargets(event)
	if err != nil || len(ids) != 2 || ids[0] != 23 || ids[1] != 24 {
		t.Fatalf("dedupe targets = %v, err=%v", ids, err)
	}

	if _, err := deerAtTargets(&sdk.Event{Message: []sdk.Segment{sdk.AtAll()}}); !errors.Is(err, errDeerTargetAll) {
		t.Fatalf("at all err = %v", err)
	}
}
