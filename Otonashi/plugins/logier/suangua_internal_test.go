package logier

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestSuanGuaEmbeddedPoolHas64CompleteEntries(t *testing.T) {
	pool := loadSuanGuaPool()
	if len(pool) != 64 {
		t.Fatalf("pool length = %d, want 64", len(pool))
	}
	if pool[0].GuaChi != "第1卦" || pool[0].Name != "乾为天·自强不息【上上卦】" {
		t.Fatalf("first entry = %+v", pool[0])
	}
	if pool[63].GuaChi != "第64卦" || pool[63].Name != "火水未济·事业未竟【中下卦】" {
		t.Fatalf("last entry = %+v", pool[63])
	}
	for index, gua := range pool {
		if strings.TrimSpace(gua.GuaChi) == "" || strings.TrimSpace(gua.Name) == "" ||
			strings.TrimSpace(gua.GuaYao) == "" || strings.TrimSpace(gua.Poetry) == "" ||
			strings.TrimSpace(gua.Description) == "" {
			t.Fatalf("entry %d incomplete: %+v", index, gua)
		}
		if !strings.Contains(gua.Poetry, "\n") {
			t.Fatalf("entry %d poem lost its line breaks: %q", index, gua.Poetry)
		}
		if !strings.Contains(gua.GuaYao, "\n") {
			t.Fatalf("entry %d yao lost its line breaks: %q", index, gua.GuaYao)
		}
	}
}

func TestSuanGuaQuestionStripsAllFourCommands(t *testing.T) {
	tests := []struct {
		text string
		want string
	}{
		{"#算一卦 明日面试", "明日面试"},
		{"算一卦明天面试", "明天面试"},
		{"#算卦 今天出行", "今天出行"},
		{"算卦", ""},
		{"#悔卦 还会回到原来的公司吗", "还会回到原来的公司吗"},
		{"悔卦", ""},
		{"#逆天改命 换个方向", "换个方向"},
		{"逆天改命", ""},
		{"算卦吗", "吗"},     // the legacy suffix behaviour is preserved
		{"帮我算卦", "帮我算卦"}, // no anchored prefix, so nothing is stripped
	}
	for _, test := range tests {
		evt := &sdk.Event{PostType: "message", Message: []sdk.Segment{{Type: "text", Data: map[string]any{"text": test.text}}}}
		if got := suanGuaQuestion(evt); got != test.want {
			t.Fatalf("suanGuaQuestion(%q) = %q, want %q", test.text, got, test.want)
		}
	}
}

func TestSuanGuaQuestionJoinsSegmentsAndCapsLongInput(t *testing.T) {
	evt := &sdk.Event{PostType: "message", Message: []sdk.Segment{
		{Type: "text", Data: map[string]any{"text": "#算卦 "}},
		{Type: "image", Data: map[string]any{"file": "ignored"}},
		{Type: "text", Data: map[string]any{"text": "跨段问题"}},
	}}
	if got := suanGuaQuestion(evt); got != "跨段问题" {
		t.Fatalf("joined question = %q", got)
	}

	long := strings.Repeat("问", suanGuaMaxQuestionRunes+40)
	evt = &sdk.Event{PostType: "message", Message: []sdk.Segment{{Type: "text", Data: map[string]any{"text": "算卦 " + long}}}}
	got := suanGuaQuestion(evt)
	if runes := []rune(got); len(runes) != suanGuaMaxQuestionRunes+1 || !strings.HasSuffix(got, "…") {
		t.Fatalf("capped question = %d runes, %q", len(runes), got)
	}
}

func TestSuanGuaRuleNewlineSemanticsDiffersFromJavaScript(t *testing.T) {
	draw := regexp.MustCompile(suanGuaDrawPattern)
	// Go's `$` means end of text, so a trailing newline prevents a hit.
	// JavaScript's `$` (without the m flag) would match before the final
	// newline, so the legacy bot accepted this input. The difference is
	// documented; the stricter Go behaviour also stops a multi-line message
	// from being mistaken for a command.
	if draw.MatchString("算卦\n") {
		t.Fatal("Go rule unexpectedly matched a trailing newline")
	}
	if draw.MatchString("算卦\n第二行") {
		t.Fatal("Go rule unexpectedly matched a multi-line message")
	}
	if !draw.MatchString("算卦 第二行") {
		t.Fatal("Go rule rejected a single-line question")
	}
}

func TestSuanGuaPickNormalisesOutOfRangeRandom(t *testing.T) {
	p := &suanGuaPlugin{guas: []suanGua{{}, {}}, random: func(int) int { return -1 }}
	if got := p.pick(); got != 1 {
		t.Fatalf("pick(-1) = %d, want 1", got)
	}
	p.random = func(int) int { return 5 }
	if got := p.pick(); got != 1 {
		t.Fatalf("pick(5) = %d, want 1", got)
	}
}

func TestSuanGuaLockSetReleasesAndRemovesEntries(t *testing.T) {
	var locks suanGuaLockSet
	release := locks.lock("account:user")
	locks.mu.Lock()
	entry := locks.entries["account:user"]
	locks.mu.Unlock()
	if entry == nil {
		t.Fatal("missing lock entry")
	}
	if entry.mu.TryLock() {
		entry.mu.Unlock()
		t.Fatal("an acquired state lock allowed a second acquisition")
	}
	release()
	if !entry.mu.TryLock() {
		t.Fatal("state lock remained locked after release")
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

type suanGuaConcurrentCall struct {
	ctx    *sdk.Context
	sender *fortuneReplyCapture
	redraw bool
}

func newSuanGuaConcurrentCall(store sdk.KVStore, accountID, userID, groupID int64, redraw bool) suanGuaConcurrentCall {
	messageType := "private"
	if groupID > 0 {
		messageType = "group"
	}
	sender := &fortuneReplyCapture{}
	return suanGuaConcurrentCall{
		ctx: &sdk.Context{
			Event: &sdk.Event{
				SelfID: accountID, UserID: userID, GroupID: groupID, MessageType: messageType,
				Sender: sdk.SenderInfo{UserID: userID, Nickname: "并发测试员"},
			},
			Runtime: sdk.RuntimeContext{AccountID: accountID, UserID: userID, GroupID: groupID, MessageType: messageType},
			Store:   store,
			Sender:  sender,
			Render:  fortuneAlwaysTextRenderer{},
		},
		sender: sender,
		redraw: redraw,
	}
}

func runSuanGuaConcurrentCalls(t *testing.T, p *suanGuaPlugin, calls []suanGuaConcurrentCall) {
	t.Helper()
	start := make(chan struct{})
	var ready sync.WaitGroup
	var done sync.WaitGroup
	ready.Add(len(calls))
	done.Add(len(calls))
	errs := make(chan error, len(calls))
	for _, call := range calls {
		call := call
		go func() {
			defer done.Done()
			ready.Done()
			<-start
			_, err := p.handle(context.Background(), call.ctx, call.redraw)
			errs <- err
		}()
	}
	ready.Wait()
	close(start)
	done.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent handle error = %v", err)
		}
	}
}

func assertSuanGuaStatuses(t *testing.T, calls []suanGuaConcurrentCall, want map[string]int) {
	t.Helper()
	got := make(map[string]int)
	for _, call := range calls {
		text := call.sender.text()
		matched := false
		for status := range want {
			if strings.Contains(text, "状态："+status) {
				got[status]++
				matched = true
			}
		}
		if !matched {
			t.Fatalf("reply has no expected status: %q", text)
		}
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("status counts = %v, want %v", got, want)
	}
}

func assertSuanGuaLocksEmpty(t *testing.T, p *suanGuaPlugin) {
	t.Helper()
	p.locks.mu.Lock()
	defer p.locks.mu.Unlock()
	if len(p.locks.entries) != 0 {
		t.Fatalf("suanGua lock entries retained = %d", len(p.locks.entries))
	}
}

func newConcurrentSuanGuaPlugin(clock func() time.Time, random func(int) int) *suanGuaPlugin {
	return NewSuanGua(SuanGuaOptions{Now: clock, Rand: random}).(*suanGuaPlugin)
}

func TestSuanGuaConcurrentFirstDrawConsumesOneDraw(t *testing.T) {
	store := newFortuneConcurrentStore()
	now := time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)
	var calls int
	var mu sync.Mutex
	p := newConcurrentSuanGuaPlugin(func() time.Time { return now }, func(int) int {
		mu.Lock()
		defer mu.Unlock()
		calls++
		return 0
	})
	concurrent := make([]suanGuaConcurrentCall, 0, 8)
	for index := 0; index < 8; index++ {
		concurrent = append(concurrent, newSuanGuaConcurrentCall(store, 10, 20, int64(100+index), false))
	}
	runSuanGuaConcurrentCalls(t, p, concurrent)
	assertSuanGuaStatuses(t, concurrent, map[string]int{
		suanGuaFirstStatus: 1,
		suanGuaReuseStatus: 7,
	})
	mu.Lock()
	draws := calls
	mu.Unlock()
	if draws != 1 {
		t.Fatalf("random calls = %d, want exactly one", draws)
	}
	record, _, found, err := p.loadRecord(context.Background(), store, suanGuaKey(10, 20))
	if err != nil || !found || record.Date != "2026-11-16" || record.Redrawn || record.Index != 0 {
		t.Fatalf("stored record = %+v, found = %v, err = %v", record, found, err)
	}
	assertSuanGuaLocksEmpty(t, p)
}

func TestSuanGuaConcurrentRedrawConsumesOneBudget(t *testing.T) {
	store := newFortuneConcurrentStore()
	now := time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)
	var calls int
	var mu sync.Mutex
	p := newConcurrentSuanGuaPlugin(func() time.Time { return now }, func(int) int {
		mu.Lock()
		defer mu.Unlock()
		calls++
		return 1
	})
	concurrent := []suanGuaConcurrentCall{
		newSuanGuaConcurrentCall(store, 10, 20, 100, true),
		newSuanGuaConcurrentCall(store, 10, 20, 200, true),
	}
	runSuanGuaConcurrentCalls(t, p, concurrent)
	assertSuanGuaStatuses(t, concurrent, map[string]int{
		suanGuaRedrawnStatus:   1,
		suanGuaExhaustedStatus: 1,
	})
	mu.Lock()
	draws := calls
	mu.Unlock()
	if draws != 1 {
		t.Fatalf("random calls = %d, want exactly one budgeted redraw", draws)
	}
	record, _, found, err := p.loadRecord(context.Background(), store, suanGuaKey(10, 20))
	if err != nil || !found || !record.Redrawn || record.Index != 1 {
		t.Fatalf("stored redraw record = %+v, found = %v, err = %v", record, found, err)
	}
	assertSuanGuaLocksEmpty(t, p)
}

func TestSuanGuaConcurrentAccountsStayIsolated(t *testing.T) {
	store := newFortuneConcurrentStore()
	now := time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)
	p := newConcurrentSuanGuaPlugin(func() time.Time { return now }, func(int) int { return 0 })
	concurrent := []suanGuaConcurrentCall{
		newSuanGuaConcurrentCall(store, 10, 20, 100, false),
		newSuanGuaConcurrentCall(store, 11, 20, 100, false),
	}
	runSuanGuaConcurrentCalls(t, p, concurrent)
	assertSuanGuaStatuses(t, concurrent, map[string]int{suanGuaFirstStatus: 2})
	for _, accountID := range []int64{10, 11} {
		record, _, found, err := p.loadRecord(context.Background(), store, suanGuaKey(accountID, 20))
		if err != nil || !found || record.Date != "2026-11-16" {
			t.Fatalf("account %d record = %+v, found = %v, err = %v", accountID, record, found, err)
		}
	}
	assertSuanGuaLocksEmpty(t, p)
}

type suanGuaNoopSender struct{}

func (suanGuaNoopSender) SendMessage(context.Context, message.Outgoing) (message.Result, error) {
	return message.Result{}, nil
}

func (suanGuaNoopSender) DeleteMessage(context.Context, int64) error { return nil }

func TestSuanGuaDescriptorDeclaresMessagesStorageAndRender(t *testing.T) {
	p := NewSuanGua(SuanGuaOptions{}).(*suanGuaPlugin)
	descriptor := p.Descriptor()
	if descriptor.ID != SuanGuaPluginID || descriptor.Version != SuanGuaVersion {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	if len(descriptor.Events) != 1 || descriptor.Events[0] != "message" {
		t.Fatalf("events = %v, want [message]", descriptor.Events)
	}
	want := map[sdk.Capability]bool{
		sdk.CapabilityMessages: true,
		sdk.CapabilityStorage:  true,
		sdk.CapabilityRender:   true,
	}
	if len(descriptor.Capabilities) != len(want) {
		t.Fatalf("capabilities = %v", descriptor.Capabilities)
	}
	for _, capability := range descriptor.Capabilities {
		if !want[capability] {
			t.Fatalf("unexpected capability %q", capability)
		}
	}
}

func TestSuanGuaRegistrationFailsWhenPolicyLacksStorage(t *testing.T) {
	manager := pluginmanager.NewWithOptions(suanGuaNoopSender{}, slog.New(slog.NewTextHandler(io.Discard, nil)), pluginmanager.Options{
		Policy: sdk.Policy{AllowedCapabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityRender}},
	})
	err := manager.Register(NewSuanGua(SuanGuaOptions{}))
	if err == nil {
		t.Fatal("registration succeeded without storage capability")
	}
	if !strings.Contains(err.Error(), SuanGuaPluginID) || !strings.Contains(err.Error(), string(sdk.CapabilityStorage)) {
		t.Fatalf("rejection error = %v", err)
	}
}

func TestSuanGuaRegisterRules(t *testing.T) {
	p := NewSuanGua(SuanGuaOptions{}).(*suanGuaPlugin)
	var rules []sdk.Rule
	router := suanGuaTestRouter{rules: &rules}
	if err := p.Register(router); err != nil {
		t.Fatal(err)
	}
	if len(rules) != 2 {
		t.Fatalf("rules = %+v", rules)
	}
	for index, want := range []string{"logier.suangua.draw", "logier.suangua.redraw"} {
		if rules[index].ID != want || rules[index].Event != "message" {
			t.Fatalf("rule %d = %+v", index, rules[index])
		}
	}
}

type suanGuaTestRouter struct {
	rules *[]sdk.Rule
}

func (r suanGuaTestRouter) Rule(rule sdk.Rule, _ sdk.HandlerFunc) error {
	*r.rules = append(*r.rules, rule)
	return nil
}

func (r suanGuaTestRouter) Task(_ sdk.Task, _ sdk.TaskFunc) error { return nil }

func (r suanGuaTestRouter) Accept(_ sdk.AcceptFunc) error { return nil }
