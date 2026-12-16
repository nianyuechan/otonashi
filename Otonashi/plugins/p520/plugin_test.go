package p520

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type captureSender struct{ msgs []sdk.Outgoing }

func (s *captureSender) SendMessage(_ context.Context, m sdk.Outgoing) (sdk.SendResult, error) {
	s.msgs = append(s.msgs, m)
	return sdk.SendResult{}, nil
}
func (*captureSender) DeleteMessage(context.Context, int64) error { return nil }
func (s *captureSender) text() string {
	if len(s.msgs) == 0 || len(s.msgs[0].Message) == 0 {
		return ""
	}
	text, _ := s.msgs[0].Message[0].Data["text"].(string)
	return text
}

type testConfigView struct{ raw json.RawMessage }

func (testConfigView) Revision() uint64 { return 1 }
func (v testConfigView) Get(key string) (json.RawMessage, bool) {
	if key == "enabled" {
		return v.raw, true
	}
	return nil, false
}

type claimArbiter struct{ higher bool }

func (a claimArbiter) ClaimsText(string) bool           { return a.higher }
func (a claimArbiter) ClaimsLiteral(string) bool        { return a.higher }
func (a claimArbiter) ClaimsHigherPriority(string) bool { return a.higher }

type recordedRule struct {
	rule    sdk.Rule
	handler sdk.HandlerFunc
}

type ruleRecorder struct {
	sdk.Router
	rules []recordedRule
}

func (r *ruleRecorder) Rule(rule sdk.Rule, handler sdk.HandlerFunc) error {
	r.rules = append(r.rules, recordedRule{rule: rule, handler: handler})
	return nil
}

func messageEvent(text string) *sdk.Event {
	return &sdk.Event{
		PostType: "message", MessageType: "group", GroupID: 100, UserID: 20,
		Message: []sdk.Segment{sdk.Text(text)},
	}
}

func shanghaiTime(year int, month time.Month, day, hour, min, sec int) time.Time {
	return time.Date(year, month, day, hour, min, sec, 0, shanghai)
}

func TestPoolWeightsAndInfo(t *testing.T) {
	if len(pool) != 14 {
		t.Fatalf("pool size = %d, want 14", len(pool))
	}
	total := 0
	seen := map[string]bool{}
	for _, item := range pool {
		if item.Weight <= 0 || item.Name == "" || item.Star == "" {
			t.Fatalf("invalid pool item %+v", item)
		}
		if seen[item.Name] {
			t.Fatalf("duplicate pool name %q", item.Name)
		}
		seen[item.Name] = true
		total += item.Weight
	}
	if totalWeight != 101 {
		t.Fatalf("totalWeight const = %d, want 101", totalWeight)
	}
	if total != totalWeight {
		t.Fatalf("total weight = %d, want %d", total, totalWeight)
	}

	open := infoText(shanghaiTime(2026, time.May, 20, 12, 0, 0))
	for _, want := range []string{
		"【520限定卡池】", "每年 5 月 20 日 00:00–24:00（上海时间）", "当前状态：开放中", "总权重 101",
	} {
		if !strings.Contains(open, want) {
			t.Fatalf("open info misses %q:\n%s", want, open)
		}
	}
	for _, item := range pool {
		want := fmt.Sprintf("%s %s %d/101（%.2f%%）", item.Star, item.Name, item.Weight, probability(item.Weight))
		if !strings.Contains(open, want) {
			t.Fatalf("open info misses %q", want)
		}
	}
	if strings.Contains(open, "？？？") {
		t.Fatalf("info advertises an outcome that cannot be drawn:\n%s", open)
	}

	closed := infoText(shanghaiTime(2026, time.May, 21, 0, 0, 0))
	if !strings.Contains(closed, "当前状态：未开放，下次开放：2027-05-20") {
		t.Fatalf("closed info = %q", closed)
	}
}

func TestWindowBoundaries(t *testing.T) {
	cases := []struct {
		name string
		now  time.Time
		open bool
	}{
		{"before-day", shanghaiTime(2026, time.May, 19, 23, 59, 59), false},
		{"start", shanghaiTime(2026, time.May, 20, 0, 0, 0), true},
		{"end-of-day", shanghaiTime(2026, time.May, 20, 23, 59, 59).Add(999 * time.Millisecond), true},
		{"after-day", shanghaiTime(2026, time.May, 21, 0, 0, 0), false},
		{"next-year", shanghaiTime(2027, time.May, 20, 12, 0, 0), true},
		{"utc-start", time.Date(2026, time.May, 19, 16, 0, 0, 0, time.UTC), true},
		{"utc-end", time.Date(2026, time.May, 20, 16, 0, 0, 0, time.UTC), false},
	}
	for _, tc := range cases {
		if got := inWindow(tc.now); got != tc.open {
			t.Fatalf("%s: inWindow(%s) = %v, want %v", tc.name, tc.now, got, tc.open)
		}
	}
	if got := nextOpening(shanghaiTime(2026, time.January, 1, 0, 0, 0)).Format("2006-01-02"); got != "2026-05-20" {
		t.Fatalf("nextOpening before window = %s", got)
	}
	if got := nextOpening(shanghaiTime(2026, time.May, 20, 12, 0, 0)).Format("2006-01-02"); got != "2027-05-20" {
		t.Fatalf("nextOpening during window = %s", got)
	}
	if got := nextOpening(shanghaiTime(2026, time.May, 21, 0, 0, 0)).Format("2006-01-02"); got != "2027-05-20" {
		t.Fatalf("nextOpening after window = %s", got)
	}
}

func TestWeightedPrizeMapping(t *testing.T) {
	roll := 0
	for _, item := range pool {
		for i := 0; i < item.Weight; i++ {
			if got := prizeAt(roll); got != item {
				t.Fatalf("prizeAt(%d) = %+v, want %+v", roll, got, item)
			}
			roll++
		}
	}
	if roll != totalWeight {
		t.Fatalf("accumulated weights = %d, want %d", roll, totalWeight)
	}
	if got := prizeAt(-1); got != pool[0] {
		t.Fatalf("prizeAt(-1) = %+v, want first", got)
	}
	if got := prizeAt(totalWeight); got != pool[len(pool)-1] {
		t.Fatalf("prizeAt(totalWeight) = %+v, want last", got)
	}
}

func TestRegisterPatternsAndHandlers(t *testing.T) {
	fixedOpen := shanghaiTime(2026, time.May, 20, 8, 0, 0)
	rolls := []int{totalWeight - 1}
	rollCalls := 0
	p := NewWithOptions(Options{
		Now: func() time.Time { return fixedOpen },
		Rand: func(n int) int {
			rollCalls++
			if n != totalWeight {
				t.Fatalf("rand bound = %d, want %d", n, totalWeight)
			}
			return rolls[0]
		},
	}).(*plugin)

	descriptor := p.Descriptor()
	if descriptor.ID != PluginID || descriptor.Priority != Priority || descriptor.Priority < 40 || descriptor.Priority > 49 {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	if len(descriptor.Events) != 1 || descriptor.Events[0] != "message" {
		t.Fatalf("events = %v", descriptor.Events)
	}
	if len(descriptor.Capabilities) != 1 || descriptor.Capabilities[0] != sdk.CapabilityMessages {
		t.Fatalf("capabilities = %v, want messages only", descriptor.Capabilities)
	}
	schema := p.ConfigSchema()
	if err := schema.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(schema.Fields) != 1 || schema.Fields[0].Key != "enabled" || schema.Fields[0].Kind != sdk.ConfigFieldBool ||
		schema.Fields[0].Default != true || schema.Fields[0].Title == "" || schema.Fields[0].Description == "" {
		t.Fatalf("schema fields = %+v", schema.Fields)
	}

	recorder := &ruleRecorder{}
	if err := p.Register(recorder); err != nil {
		t.Fatal(err)
	}
	if len(recorder.rules) != 2 || recorder.rules[0].rule.ID != "p520.draw" || recorder.rules[1].rule.ID != "p520.info" {
		t.Fatalf("registered rules = %+v", recorder.rules)
	}
	drawRe := regexp.MustCompile(recorder.rules[0].rule.Pattern)
	for _, text := range []string{"咱俩试试", "咱俩试试？", "咱俩试试?", "#咱俩试试？", "/咱俩试试"} {
		if !drawRe.MatchString(text) {
			t.Fatalf("draw rule does not match %q", text)
		}
	}
	for _, text := range []string{"咱俩试试吧", "520卡池", "看看咱俩试试"} {
		if drawRe.MatchString(text) {
			t.Fatalf("draw rule unexpectedly matches %q", text)
		}
	}
	infoRe := regexp.MustCompile(recorder.rules[1].rule.Pattern)
	for _, text := range []string{"520卡池", "#520卡池", "/520卡池"} {
		if !infoRe.MatchString(text) {
			t.Fatalf("info rule does not match %q", text)
		}
	}
	for _, text := range []string{"520卡池？", "看看520卡池", "520"} {
		if infoRe.MatchString(text) {
			t.Fatalf("info rule unexpectedly matches %q", text)
		}
	}

	// Draw inside the window consumes one bounded roll and replies the picked name.
	sender := &captureSender{}
	c := &sdk.Context{Runtime: sdk.RuntimeContext{AccountID: 1}, Event: messageEvent("咱俩试试？"), Sender: sender}
	result, err := recorder.rules[0].handler(t.Context(), c)
	if err != nil || result != sdk.Stop || rollCalls != 1 {
		t.Fatalf("draw result=%v err=%v rollCalls=%d", result, err, rollCalls)
	}
	if got, want := sender.text(), pool[len(pool)-1].Name; got != want {
		t.Fatalf("draw reply = %q, want %q", got, want)
	}

	// Info always replies and never consumes the random source.
	infoSender := &captureSender{}
	infoCtx := &sdk.Context{Runtime: sdk.RuntimeContext{AccountID: 1}, Event: messageEvent("#520卡池"), Sender: infoSender}
	result, err = recorder.rules[1].handler(t.Context(), infoCtx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("info result=%v err=%v", result, err)
	}
	if text := infoSender.text(); !strings.Contains(text, "【520限定卡池】") || !strings.Contains(text, "总权重 101") || rollCalls != 1 {
		t.Fatalf("info reply = %q, rollCalls=%d", text, rollCalls)
	}

	// Outside the window the draw is rejected without touching the random source.
	closedNow := shanghaiTime(2026, time.May, 21, 0, 0, 0)
	p.now = func() time.Time { return closedNow }
	closedSender := &captureSender{}
	closedCtx := &sdk.Context{Runtime: sdk.RuntimeContext{AccountID: 1}, Event: messageEvent("咱俩试试"), Sender: closedSender}
	result, err = recorder.rules[0].handler(t.Context(), closedCtx)
	if err != nil || result != sdk.Stop || rollCalls != 1 {
		t.Fatalf("closed draw result=%v err=%v rollCalls=%d", result, err, rollCalls)
	}
	if got := closedSender.text(); !strings.Contains(got, "下次开放：2027-05-20") {
		t.Fatalf("closed draw reply = %q", got)
	}
}

func TestDisabledAndHigherPriorityYield(t *testing.T) {
	fixed := shanghaiTime(2026, time.May, 20, 10, 0, 0)
	p := NewWithOptions(Options{Now: func() time.Time { return fixed }, Rand: func(int) int { return 0 }}).(*plugin)
	recorder := &ruleRecorder{}
	if err := p.Register(recorder); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		ctx  func(*captureSender) *sdk.Context
	}{
		{"disabled", func(s *captureSender) *sdk.Context {
			return &sdk.Context{Runtime: sdk.RuntimeContext{AccountID: 1}, Event: messageEvent("咱俩试试"), Sender: s,
				Config: testConfigView{raw: json.RawMessage("false")}}
		}},
		{"higher-priority-claim", func(s *captureSender) *sdk.Context {
			return &sdk.Context{Runtime: sdk.RuntimeContext{AccountID: 1}, Event: messageEvent("咱俩试试"), Sender: s,
				Commands: claimArbiter{higher: true}}
		}},
	}
	for _, tc := range tests {
		for _, rule := range recorder.rules {
			sender := &captureSender{}
			result, err := rule.handler(t.Context(), tc.ctx(sender))
			if err != nil || result != sdk.Next || len(sender.msgs) != 0 {
				t.Fatalf("%s %s: result=%v err=%v replies=%d", tc.name, rule.rule.ID, result, err, len(sender.msgs))
			}
		}
	}

	// Missing or malformed enabled values are treated as enabled.
	for _, raw := range []json.RawMessage{json.RawMessage("true"), json.RawMessage("\"bad\"")} {
		sender := &captureSender{}
		c := &sdk.Context{Runtime: sdk.RuntimeContext{AccountID: 1}, Event: messageEvent("520卡池"), Sender: sender,
			Config: testConfigView{raw: raw}}
		result, err := recorder.rules[1].handler(t.Context(), c)
		if err != nil || result != sdk.Stop || len(sender.msgs) != 1 {
			t.Fatalf("config %s: result=%v err=%v replies=%d", raw, result, err, len(sender.msgs))
		}
	}

	for _, rule := range recorder.rules {
		if result, err := rule.handler(t.Context(), nil); err != nil || result != sdk.Next {
			t.Fatalf("nil context %s: result=%v err=%v", rule.rule.ID, result, err)
		}
	}
}
