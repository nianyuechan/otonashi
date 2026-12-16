package rhythmsign

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestDaily(t *testing.T) {
	d := time.Date(2026, 12, 15, 0, 0, 0, 0, time.FixedZone("east", 8*3600))
	s := daily(d, 1, 3)
	if daily(d.Add(23*time.Hour), 1, 3) != s || daily(d.Add(-time.Second), 1, 3) == s || !strings.Contains(s, "2026-12-15") || !strings.Contains(s, "宜 ·") || !strings.Contains(s, "忌 ·") {
		t.Fatal(s)
	}
	for n := range 256 {
		if !regexp.MustCompile(`人品 (?:100|[0-9]{1,2}) / 100`).MatchString(daily(d, 2, int64(n))) {
			t.Fatal(n)
		}
	}
}
func TestNamespaced(t *testing.T) {
	r := regexp.MustCompile(pattern)
	if !r.MatchString("#pgr 今日人品") || !r.MatchString("/PHIjrrp") || r.MatchString("#今日人品") || r.MatchString("#今日运势") {
		t.Fatal("command overlap")
	}
}

func TestInjectedClock(t *testing.T) {
	fixed := time.Date(2026, 12, 15, 10, 0, 0, 0, time.FixedZone("east", 8*3600))
	p := plugin{now: func() time.Time { return fixed }}
	r := &ruleRecorder{}
	if err := p.Register(r); err != nil {
		t.Fatal(err)
	}
	sender := &captureSender{}
	c := &sdk.Context{Runtime: sdk.RuntimeContext{AccountID: 1}, Sender: sender, Event: &sdk.Event{UserID: 3, Message: []sdk.Segment{sdk.Text("#pgr今日人品")}}}
	if result, err := r.handler(t.Context(), c); err != nil || result != sdk.Stop {
		t.Fatalf("handler result = %v err = %v", result, err)
	}
	if got := sender.text(); got != daily(fixed, 1, 3) {
		t.Fatalf("reply = %q, want injected-clock daily text", got)
	}
}

type ruleRecorder struct {
	sdk.Router
	rule    sdk.Rule
	handler sdk.HandlerFunc
}

func (r *ruleRecorder) Rule(rule sdk.Rule, handler sdk.HandlerFunc) error {
	r.rule, r.handler = rule, handler
	return nil
}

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
	t, _ := s.msgs[0].Message[0].Data["text"].(string)
	return t
}
