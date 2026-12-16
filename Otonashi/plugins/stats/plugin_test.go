package stats

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type fakeSender struct {
	mu       sync.Mutex
	outgoing []sdk.Outgoing
}

func (s *fakeSender) SendMessage(_ context.Context, out sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outgoing = append(s.outgoing, out)
	return sdk.SendResult{}, nil
}

func (s *fakeSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *fakeSender) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.outgoing)
}

func (s *fakeSender) lastText() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.outgoing) == 0 {
		return ""
	}
	var builder strings.Builder
	for _, segment := range s.outgoing[len(s.outgoing)-1].Message {
		if text, ok := segment.Data["text"].(string); ok {
			builder.WriteString(text)
		}
	}
	return builder.String()
}

type fakeConfig map[string]json.RawMessage

func (f fakeConfig) Revision() uint64 { return 1 }

func (f fakeConfig) Get(key string) (json.RawMessage, bool) {
	value, ok := f[key]
	return value, ok
}

func mustConfig(t *testing.T, values map[string]any) fakeConfig {
	t.Helper()
	config := fakeConfig{}
	for key, value := range values {
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("encode %s: %v", key, err)
		}
		config[key] = encoded
	}
	return config
}

type fakeProvider struct {
	snapshots map[Window]Snapshot
	overview  Overview
	err       error
	calls     []Window
	scopes    []Scope
}

func (f *fakeProvider) Snapshot(_ context.Context, window Window, scope Scope) (Snapshot, error) {
	f.calls = append(f.calls, window)
	f.scopes = append(f.scopes, scope)
	if f.err != nil {
		return Snapshot{}, f.err
	}
	return f.snapshots[window], nil
}

func (f *fakeProvider) Overview() Overview { return f.overview }

type fakeRouter struct {
	rules []sdk.Rule
}

func (r *fakeRouter) Rule(rule sdk.Rule, _ sdk.HandlerFunc) error {
	r.rules = append(r.rules, rule)
	return nil
}

func (r *fakeRouter) Accept(sdk.AcceptFunc) error       { return nil }
func (r *fakeRouter) Task(sdk.Task, sdk.TaskFunc) error { return nil }

func groupEvent(text string) *sdk.Event {
	return &sdk.Event{
		SelfID: 10000, GroupID: 20000, MessageType: "group",
		Message: []sdk.Segment{sdk.Text(text)},
	}
}

func newTestContext(event *sdk.Event, config sdk.ConfigView, master bool) (*sdk.Context, *fakeSender) {
	sender := &fakeSender{}
	return &sdk.Context{
		Event: event, Sender: sender, Config: config,
		Permissions: sdk.Permissions{IsMaster: master},
	}, sender
}

type blockedRenderer struct{ t *testing.T }

func (r blockedRenderer) Render(context.Context, sdk.RenderRequest) (sdk.RenderImage, error) {
	r.t.Errorf("renderer must not be used for an all-zero scope")
	return sdk.RenderImage{}, nil
}

func (r blockedRenderer) RenderWithFallback(context.Context, sdk.RenderRequest) sdk.RenderOutcome {
	r.t.Errorf("renderer must not be used for an all-zero scope")
	return sdk.RenderOutcome{}
}

func sampleEntry(pluginID, ruleID string, count uint64) Entry {
	return Entry{PluginID: pluginID, RuleID: ruleID, Stage: StageRule, Description: ruleID, Count: count}
}

func TestDescriptorIsReadOnly(t *testing.T) {
	descriptor := New(Options{}).Descriptor()
	if descriptor.ID != PluginID || descriptor.Priority != Priority {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	hasRender, hasMessages, hasStorage := false, false, false
	for _, capability := range descriptor.Capabilities {
		switch capability {
		case sdk.CapabilityRender:
			hasRender = true
		case sdk.CapabilityMessages:
			hasMessages = true
		case sdk.CapabilityStorage:
			hasStorage = true
		}
	}
	if !hasRender || !hasMessages || hasStorage {
		t.Fatalf("capabilities = %v, want messages+render and no storage", descriptor.Capabilities)
	}
}

func TestRegisterDeclaresThreeCommands(t *testing.T) {
	router := &fakeRouter{}
	if err := New(Options{}).Register(router); err != nil {
		t.Fatalf("Register: %v", err)
	}
	want := map[string]sdk.Permission{
		"stats.rank":    sdk.PermissionAll,
		"stats.global":  sdk.PermissionMaster,
		"stats.inspect": sdk.PermissionMaster,
	}
	if len(router.rules) != len(want) {
		t.Fatalf("rules = %d, want %d", len(router.rules), len(want))
	}
	for _, rule := range router.rules {
		if rule.Permission != want[rule.ID] {
			t.Errorf("rule %s permission = %q, want %q", rule.ID, rule.Permission, want[rule.ID])
		}
	}
}

func TestLoadSettingsDefaultsAndClamps(t *testing.T) {
	defaults := loadSettings(nil)
	if !defaults.enabled || defaults.masterOnly || defaults.topN != 10 || defaults.window != WindowDay ||
		defaults.cooldown != 3*time.Second || !defaults.showFootnotes {
		t.Fatalf("defaults = %+v", defaults)
	}
	clamped := loadSettings(mustConfig(t, map[string]any{
		"top_n": 99, "window": "本月", "cooldown_seconds": -5, "enabled": false, "master_only": true,
	}))
	if clamped.topN != 20 || clamped.window != WindowMonth || clamped.cooldown != 0 ||
		clamped.enabled || !clamped.masterOnly {
		t.Fatalf("clamped = %+v", clamped)
	}
	if low := loadSettings(mustConfig(t, map[string]any{"top_n": 1})); low.topN != 3 {
		t.Fatalf("top_n floor = %d, want 3", low.topN)
	}
	if bad := loadSettings(mustConfig(t, map[string]any{"window": "nonsense"})); bad.window != WindowDay {
		t.Fatalf("invalid window = %v, want day", bad.window)
	}
}

func TestRankPrivateChatExplainsUsage(t *testing.T) {
	plugin := New(Options{Provider: &fakeProvider{}}).(*plugin)
	event := groupEvent("#指令排行")
	event.GroupID = 0
	event.UserID = 10000
	event.MessageType = "private"
	sctx, sender := newTestContext(event, nil, false)
	result, err := plugin.handleRank(context.Background(), sctx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("result = %v err = %v", result, err)
	}
	if !strings.Contains(sender.lastText(), "请在群聊中使用") {
		t.Fatalf("reply = %q", sender.lastText())
	}
}

func TestRankMasterOnlyGate(t *testing.T) {
	plugin := New(Options{Provider: &fakeProvider{}}).(*plugin)
	sctx, sender := newTestContext(groupEvent("#指令排行"), mustConfig(t, map[string]any{"master_only": true}), false)
	if _, err := plugin.handleRank(context.Background(), sctx); err != nil {
		t.Fatalf("handleRank: %v", err)
	}
	if !strings.Contains(sender.lastText(), "暂无权限") {
		t.Fatalf("reply = %q", sender.lastText())
	}
}

func TestRankDisabledStaysSilent(t *testing.T) {
	plugin := New(Options{Provider: &fakeProvider{}}).(*plugin)
	sctx, sender := newTestContext(groupEvent("#指令排行"), mustConfig(t, map[string]any{"enabled": false}), false)
	result, err := plugin.handleRank(context.Background(), sctx)
	if err != nil || result != sdk.Next || sender.count() != 0 {
		t.Fatalf("result = %v err = %v replies = %d", result, err, sender.count())
	}
}

func TestRankCooldownSilencesRepeat(t *testing.T) {
	provider := &fakeProvider{snapshots: map[Window]Snapshot{
		WindowDay: {Window: WindowDay, Total: 7, WindowCount: 7, Max: 7, Entries: []Entry{sampleEntry("logier.sign", "logier.sign", 7)}},
	}}
	plugin := New(Options{Provider: provider}).(*plugin)
	clock := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	plugin.now = func() time.Time { return clock }
	sctx, sender := newTestContext(groupEvent("#指令排行"), nil, false)

	if _, err := plugin.handleRank(context.Background(), sctx); err != nil {
		t.Fatalf("first: %v", err)
	}
	if sender.count() != 1 {
		t.Fatalf("first replies = %d, want 1", sender.count())
	}
	if result, err := plugin.handleRank(context.Background(), sctx); err != nil || result != sdk.Next {
		t.Fatalf("second = %v/%v, want silent Next", result, err)
	}
	if sender.count() != 1 {
		t.Fatalf("cooldown should not send, replies = %d", sender.count())
	}
	clock = clock.Add(4 * time.Second)
	if _, err := plugin.handleRank(context.Background(), sctx); err != nil {
		t.Fatalf("third: %v", err)
	}
	if sender.count() != 2 {
		t.Fatalf("after cooldown replies = %d, want 2", sender.count())
	}
}

func TestRankWindowArgumentOverridesConfig(t *testing.T) {
	provider := &fakeProvider{snapshots: map[Window]Snapshot{WindowTotal: {Window: WindowTotal, Total: 9}}}
	plugin := New(Options{Provider: provider}).(*plugin)
	sctx, _ := newTestContext(groupEvent("#指令排行 累计"), mustConfig(t, map[string]any{"cooldown_seconds": 0}), false)
	if _, err := plugin.handleRank(context.Background(), sctx); err != nil {
		t.Fatalf("handleRank: %v", err)
	}
	if len(provider.calls) != 1 || provider.calls[0] != WindowTotal {
		t.Fatalf("provider windows = %v, want [total]", provider.calls)
	}
	if provider.scopes[0] != (Scope{AccountID: 10000, GroupID: 20000}) {
		t.Fatalf("scope = %+v", provider.scopes[0])
	}
}

func TestRankProviderErrorFallsBackToText(t *testing.T) {
	plugin := New(Options{Provider: &fakeProvider{err: context.DeadlineExceeded}}).(*plugin)
	sctx, sender := newTestContext(groupEvent("#指令排行"), nil, false)
	if _, err := plugin.handleRank(context.Background(), sctx); err != nil {
		t.Fatalf("handleRank: %v", err)
	}
	if !strings.Contains(sender.lastText(), "统计暂时不可用") {
		t.Fatalf("reply = %q", sender.lastText())
	}
}

func TestGlobalReadsThreeWindows(t *testing.T) {
	provider := &fakeProvider{
		snapshots: map[Window]Snapshot{
			WindowDay:   {Window: WindowDay, WindowCount: 3, Max: 3, Entries: []Entry{sampleEntry("logier.sign", "logier.sign", 3)}},
			WindowMonth: {Window: WindowMonth, WindowCount: 8},
			WindowTotal: {Window: WindowTotal, Total: 21},
		},
		overview: Overview{Failed: 1, Denied: 2, Cooldown: 4},
	}
	plugin := New(Options{Provider: provider}).(*plugin)
	sctx, sender := newTestContext(groupEvent("#全局指令统计"), nil, true)
	if _, err := plugin.handleGlobal(context.Background(), sctx); err != nil {
		t.Fatalf("handleGlobal: %v", err)
	}
	if len(provider.calls) != 3 || provider.calls[0] != WindowDay || provider.calls[1] != WindowMonth || provider.calls[2] != WindowTotal {
		t.Fatalf("provider windows = %v", provider.calls)
	}
	text := sender.lastText()
	for _, want := range []string{"全局指令统计", "21", "失败 1", "今日榜单"} {
		if !strings.Contains(text, want) {
			t.Fatalf("reply missing %q: %q", want, text)
		}
	}
	if provider.scopes[0] != (Scope{}) {
		t.Fatalf("global scope = %+v", provider.scopes[0])
	}
}

func TestInspectMatchesAndReportsMissing(t *testing.T) {
	provider := &fakeProvider{snapshots: map[Window]Snapshot{
		WindowDay: {Window: WindowDay, WindowCount: 15, Max: 10, Entries: []Entry{
			{PluginID: "logier.sign", RuleID: "logier.sign", Stage: StageRule, Description: "签到", Count: 10},
			{PluginID: "logier.deer", RuleID: "logier.deer", Stage: StageRule, Description: "打牌", Count: 5},
		}},
	}}
	plugin := New(Options{Provider: provider}).(*plugin)
	sctx, sender := newTestContext(groupEvent("#指令统计 签到"), nil, true)
	if _, err := plugin.handleInspect(context.Background(), sctx); err != nil {
		t.Fatalf("handleInspect: %v", err)
	}
	if text := sender.lastText(); !strings.Contains(text, "签到") {
		t.Fatalf("reply = %q", text)
	}

	missing, missingSender := newTestContext(groupEvent("#指令统计 不存在"),
		mustConfig(t, map[string]any{"cooldown_seconds": 0}), true)
	if _, err := plugin.handleInspect(context.Background(), missing); err != nil {
		t.Fatalf("handleInspect missing: %v", err)
	}
	if !strings.Contains(missingSender.lastText(), "没有找到") {
		t.Fatalf("reply = %q", missingSender.lastText())
	}
}

func TestMatchEntriesCoversPluginAndDescription(t *testing.T) {
	entries := []Entry{
		{PluginID: "webpage.auto", PluginName: "自动网页解析", RuleID: "webpage.auto.url", Description: "识别链接"},
		{PluginID: "logier.sign", RuleID: "logier.sign", Description: "签到"},
	}
	if got := matchEntries(entries, "网页"); len(got) != 1 || got[0].RuleID != "webpage.auto.url" {
		t.Fatalf("plugin name match = %+v", got)
	}
	if got := matchEntries(entries, "签到"); len(got) != 1 || got[0].RuleID != "logier.sign" {
		t.Fatalf("description match = %+v", got)
	}
	if got := matchEntries(entries, "  "); got != nil {
		t.Fatalf("blank query = %+v", got)
	}
}

func TestFormatCountScales(t *testing.T) {
	cases := map[uint64]string{0: "0", 9999: "9999", 12345: "1.2 万", 123456789: "1.23 亿"}
	for input, want := range cases {
		if got := formatCount(input); got != want {
			t.Errorf("formatCount(%d) = %q, want %q", input, got, want)
		}
	}
}

func TestBuildRowsMarksTopAndClampsPercent(t *testing.T) {
	rows := buildRows([]Entry{
		sampleEntry("a.a", "a.a", 10), sampleEntry("b.b", "b.b", 8),
		sampleEntry("c.c", "c.c", 5), sampleEntry("d.d", "d.d", 1),
	}, 10)
	if len(rows) != 4 || !rows[0].Top || !rows[2].Top || rows[3].Top {
		t.Fatalf("rows = %+v", rows)
	}
	if rows[0].Percent != 100 || rows[3].Percent != 10 {
		t.Fatalf("percents = %d/%d", rows[0].Percent, rows[3].Percent)
	}
	if tiny := barPercent(1, 1000); tiny != 4 {
		t.Fatalf("min percent = %d, want 4", tiny)
	}
}

func TestCardTemplateRendersAllViews(t *testing.T) {
	entries := []Entry{
		{PluginID: "webpage.auto", PluginName: "自动网页解析", RuleID: "webpage.auto.url",
			Description: strings.Repeat("很长很长的指令名称", 4), Count: 42},
		sampleEntry("logier.sign", "logier.sign", 7),
	}
	settings := settings{topN: 10, showFootnotes: true}
	rank := buildRankCard(WindowTotal, Snapshot{
		Window: WindowTotal, Total: 49, WindowCount: 49, Max: 42, Entries: entries,
	}, entries, settings)
	global := buildGlobalCard(
		WindowDay,
		Snapshot{Window: WindowDay, WindowCount: 5, Max: 5, Entries: entries[:1]},
		Snapshot{Window: WindowMonth, WindowCount: 9},
		Snapshot{Window: WindowTotal, Total: 49},
		entries[:1], Overview{Failed: 1, Denied: 2, Cooldown: 3}, settings)
	inspect := buildInspectCard("网页", WindowDay, Snapshot{
		Window: WindowDay, Total: 49, WindowCount: 49, Max: 42, Entries: entries,
	}, entries[:1], settings)
	empty := buildRankCard(WindowDay, Snapshot{Window: WindowDay}, nil, settings)

	for name, data := range map[string]cardData{
		"rank": rank, "global": global, "inspect": inspect, "empty": empty,
	} {
		rendered, err := statsCardTemplate.Render(data)
		if err != nil {
			t.Fatalf("%s render: %v", name, err)
		}
		for _, want := range []string{`id="ready"`, "<html", "card-footer"} {
			if !strings.Contains(rendered, want) {
				t.Fatalf("%s missing %q", name, want)
			}
		}
		if strings.Contains(rendered, "{{") {
			t.Fatalf("%s left template actions: %s", name, rendered[:200])
		}
	}
	rendered, err := statsCardTemplate.Render(rank)
	if err != nil {
		t.Fatalf("rank render: %v", err)
	}
	if !strings.Contains(rendered, "42") || !strings.Contains(rendered, "很长很长的指令名称") {
		t.Fatalf("rank content missing: %s", rendered)
	}
	if rank.Height <= 0 || rank.Height > cardMaxHeight {
		t.Fatalf("rank height = %d", rank.Height)
	}
	if empty.Height != cardEmptyHeight {
		t.Fatalf("empty height = %d, want %d", empty.Height, cardEmptyHeight)
	}
	if !inspect.Detail || inspect.DetailName == "" || inspect.DetailShare == "" {
		t.Fatalf("inspect detail = %+v", inspect)
	}
}

func TestCardTemplateRegistersSingleDataDrivenInlineStyle(t *testing.T) {
	entry := sampleEntry("logier.sign", "logier.sign", 7)
	settings := settings{topN: 10, showFootnotes: true}
	single := buildRankCard(WindowTotal, Snapshot{
		Window: WindowTotal, Total: 7, WindowCount: 7, Max: 7, Entries: []Entry{entry},
	}, []Entry{entry}, settings)
	rendered, err := statsCardTemplate.Render(single)
	if err != nil {
		t.Fatalf("rank render: %v", err)
	}
	// The progress bar width is the only data-driven inline style allowed in
	// this card (see docs/plugin-development.md §7 tiering rule); it must be
	// registered here so a second inline style cannot appear unnoticed.
	if got := strings.Count(rendered, `style="`); got != 1 {
		t.Fatalf("inline style count = %d, want exactly 1", got)
	}
	percent := barPercent(7, 7)
	if want := fmt.Sprintf(`style="width:%d%%"`, percent); !strings.Contains(rendered, want) {
		t.Fatalf("rendered card missing %q", want)
	}
}

func TestSplitRankCommandHonoursAliases(t *testing.T) {
	cases := []struct {
		text   string
		window Window
		has    bool
		rest   string
	}{
		{"#指令排行", "", false, ""},
		{"/指令排行 累计", "", false, "累计"},
		{"#今日指令排行", WindowDay, true, ""},
		{"#本月指令排行", WindowMonth, true, ""},
		{"#累计触发排行", WindowTotal, true, ""},
		{"#触发排行", "", false, ""},
		{"#功能排行 本月", "", false, "本月"},
	}
	for _, testCase := range cases {
		window, has, rest := splitRankCommand(testCase.text)
		if window != testCase.window || has != testCase.has || rest != testCase.rest {
			t.Errorf("splitRankCommand(%q) = %v/%v/%q, want %v/%v/%q",
				testCase.text, window, has, rest, testCase.window, testCase.has, testCase.rest)
		}
	}
}

func TestRankWindowAliasSelectsWindow(t *testing.T) {
	cases := []struct {
		text string
		want Window
	}{
		{"#今日指令排行", WindowDay},
		{"#本月指令排行", WindowMonth},
		{"#触发排行", WindowDay},
		{"#功能排行 累计", WindowTotal},
	}
	for _, testCase := range cases {
		provider := &fakeProvider{snapshots: map[Window]Snapshot{
			WindowDay:   {Window: WindowDay, Total: 3, WindowCount: 3, Max: 3, Entries: []Entry{sampleEntry("logier.a", "logier.a", 3)}},
			WindowMonth: {Window: WindowMonth, Total: 3, WindowCount: 3, Max: 3, Entries: []Entry{sampleEntry("logier.a", "logier.a", 3)}},
			WindowTotal: {Window: WindowTotal, Total: 3, WindowCount: 3, Max: 3, Entries: []Entry{sampleEntry("logier.a", "logier.a", 3)}},
		}}
		plugin := New(Options{Provider: provider}).(*plugin)
		sctx, _ := newTestContext(groupEvent(testCase.text), mustConfig(t, map[string]any{"cooldown_seconds": 0}), false)
		if _, err := plugin.handleRank(context.Background(), sctx); err != nil {
			t.Fatalf("%s: %v", testCase.text, err)
		}
		if len(provider.calls) != 1 || provider.calls[0] != testCase.want {
			t.Fatalf("%s windows = %v, want [%v]", testCase.text, provider.calls, testCase.want)
		}
	}
}

func TestRankAllZeroRepliesText(t *testing.T) {
	plugin := New(Options{Provider: &fakeProvider{}}).(*plugin)
	sctx, sender := newTestContext(groupEvent("#指令排行"), mustConfig(t, map[string]any{"cooldown_seconds": 0}), false)
	sctx.Render = blockedRenderer{t: t}
	result, err := plugin.handleRank(context.Background(), sctx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("result = %v err = %v", result, err)
	}
	if sender.count() != 1 || !strings.Contains(sender.lastText(), "唤醒音无") {
		t.Fatalf("replies = %d text = %q", sender.count(), sender.lastText())
	}
}

func TestGlobalWindowArgumentSelectsRows(t *testing.T) {
	day := sampleEntry("logier.day", "logier.day", 3)
	month := sampleEntry("logier.month", "logier.month", 7)
	provider := &fakeProvider{snapshots: map[Window]Snapshot{
		WindowDay:   {Window: WindowDay, WindowCount: 3, Max: 3, Entries: []Entry{day}},
		WindowMonth: {Window: WindowMonth, WindowCount: 7, Max: 7, Entries: []Entry{month}},
		WindowTotal: {Window: WindowTotal, Total: 10, WindowCount: 10, Max: 7, Entries: []Entry{month, day}},
	}}
	plugin := New(Options{Provider: provider}).(*plugin)
	sctx, sender := newTestContext(groupEvent("#全局指令统计 本月"), nil, true)
	if _, err := plugin.handleGlobal(context.Background(), sctx); err != nil {
		t.Fatalf("handleGlobal: %v", err)
	}
	text := sender.lastText()
	if !strings.Contains(text, "本月榜单") || !strings.Contains(text, "logier.month") {
		t.Fatalf("reply = %q", text)
	}
	if strings.Contains(text, "logier.day") {
		t.Fatalf("reply leaked the day window: %q", text)
	}
}

func TestGlobalAllZeroRepliesText(t *testing.T) {
	plugin := New(Options{Provider: &fakeProvider{}}).(*plugin)
	sctx, sender := newTestContext(groupEvent("#全局指令统计"), nil, true)
	sctx.Render = blockedRenderer{t: t}
	result, err := plugin.handleGlobal(context.Background(), sctx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("result = %v err = %v", result, err)
	}
	if sender.count() != 1 || !strings.Contains(sender.lastText(), "还没有任何指令回响") {
		t.Fatalf("replies = %d text = %q", sender.count(), sender.lastText())
	}
}

func TestInspectShareKeepsOneDecimal(t *testing.T) {
	matches := []Entry{
		{PluginID: "logier.sign", RuleID: "logier.sign", Description: "签到", Count: 1},
		sampleEntry("logier.other", "logier.other", 1),
	}
	card := buildInspectCard("签到", WindowDay, Snapshot{
		Window: WindowDay, Total: 3, WindowCount: 3, Max: 1, Entries: matches,
	}, matches, settings{topN: 10})
	if card.DetailShare != "占本窗口 33.3%" {
		t.Fatalf("detail share = %q, want 33.3%%", card.DetailShare)
	}
}

func TestFallbacksStayReadable(t *testing.T) {
	entry := sampleEntry("logier.sign", "logier.sign", 12)
	snapshot := Snapshot{Window: WindowDay, Total: 20, WindowCount: 12, Max: 12, Entries: []Entry{entry}}
	if text := rankFallback(WindowDay, snapshot, []Entry{entry}); !strings.Contains(text, "1. logier.sign") {
		t.Fatalf("rank fallback = %q", text)
	}
	if text := globalFallback(WindowDay, snapshot, snapshot, snapshot, []Entry{entry}, Overview{Failed: 2}); !strings.Contains(text, "失败 2") {
		t.Fatalf("global fallback = %q", text)
	}
	if text := inspectFallback("签到", WindowDay, snapshot, []Entry{entry}); !strings.Contains(text, "规则阶段") {
		t.Fatalf("inspect fallback = %q", text)
	}
	if text := rankFallback(WindowDay, Snapshot{}, nil); !strings.Contains(text, "还没有") {
		t.Fatalf("empty rank fallback = %q", text)
	}
}
