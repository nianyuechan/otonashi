package wordcloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"math/rand"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type settings map[string]string

func (settings) Revision() uint64                       { return 1 }
func (s settings) Get(k string) (json.RawMessage, bool) { v, ok := s[k]; return json.RawMessage(v), ok }

type router struct {
	sdk.Router
	accept sdk.AcceptFunc
	rule   sdk.Rule
	handle sdk.HandlerFunc
}

func (r *router) Accept(a sdk.AcceptFunc) error { r.accept = a; return nil }
func (r *router) Rule(rule sdk.Rule, h sdk.HandlerFunc) error {
	r.rule = rule
	r.handle = h
	return nil
}

type sender struct {
	sdk.Sender
	replies []sdk.Segment
}

func (s *sender) SendMessage(_ context.Context, out sdk.Outgoing) (sdk.SendResult, error) {
	s.replies = append(s.replies, out.Message...)
	return sdk.SendResult{}, nil
}
func (s *sender) last() string {
	text, _ := s.replies[len(s.replies)-1].Data["text"].(string)
	return text
}

type renderer struct {
	sdk.Renderer
	req    sdk.RenderRequest
	result sdk.RenderOutcome
}

func (r *renderer) RenderWithFallback(_ context.Context, req sdk.RenderRequest) sdk.RenderOutcome {
	r.req = req
	return r.result
}

func fixture(t *testing.T) (*plugin, *router, *sdk.Context, *sender, *memory) {
	t.Helper()
	m := newMemory()
	p := NewWithOptions(Options{Now: func() time.Time { return m.now }, Seed: 42}).(*plugin)
	r := &router{}
	if err := p.Register(r); err != nil {
		t.Fatal(err)
	}
	if err := p.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.Stop(context.Background()); err != nil {
			t.Error(err)
		}
	})
	s := &sender{}
	c := &sdk.Context{Store: m, Sender: s, Event: &sdk.Event{PostType: "message", MessageType: "group", SelfID: 1, GroupID: 2, UserID: 3}}
	return p, r, c, s, m
}

func (r *router) run(t *testing.T, c *sdk.Context, text string) sdk.Result {
	t.Helper()
	ctx := context.Background()
	c.Event.Message = []sdk.Segment{sdk.Text(text)}
	if decision, err := r.accept(ctx, c); err != nil || decision != sdk.AcceptNextPlugin {
		t.Fatal("accept consumed event")
	}
	if !regexp.MustCompile(r.rule.Pattern).MatchString(text) {
		return sdk.Next
	}
	result, err := r.handle(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestDescriptorAndConfig(t *testing.T) {
	p := New()
	d := p.Descriptor()
	if d.ID != "wordcloud" || d.Priority != 48 || !slices.Equal(d.Events, []string{"message"}) || !slices.Equal(d.Capabilities, []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityStorage, sdk.CapabilityRender}) {
		t.Fatalf("descriptor %+v", d)
	}
	schema := p.(sdk.ConfigSchemaProvider).ConfigSchema()
	if err := schema.Validate(); err != nil || len(schema.Fields) != 5 {
		t.Fatalf("schema %v", err)
	}
	defaults := configFor(nil)
	if !defaults.enabled || defaults.minimum != 5 || defaults.limit != 60 || defaults.cooldown != 15 {
		t.Fatal("defaults")
	}
	v := configFor(settings{"enabled": "false", "max_words": "500", "min_word_count": "0", "cooldown_seconds": "0", "extra_stopwords": `"Go, 奶茶，rust"`})
	if v.enabled || v.limit != 100 || v.minimum != 1 || v.cooldown != 0 || !v.extra["go"] || !v.extra["奶茶"] || !v.extra["rust"] || configFor(settings{"max_words": "1"}).limit != 20 {
		t.Errorf("settings %+v", v)
	}
}

func TestCommandsAndFallback(t *testing.T) {
	_, r, c, s, m := fixture(t)
	c.Config = settings{"cooldown_seconds": "0"}
	record(t, m, delta{scope{1, 2}, 3, m.now.AddDate(0, 0, -6), counts{"前日": 10}})
	record(t, m, delta{scope{1, 2}, 4, m.now, counts{"群友": 12}})
	r.run(t, c, "Go Rust Steam 游戏 周末 咖啡 开黑 显卡")
	for _, tc := range []struct {
		cmd, title   string
		past, others bool
	}{
		{"#今日词云", "今日词云", false, true}, {"群词云", "今日词云", false, true},
		{"/七日词云", "本周词云", true, true}, {"#本周词云", "本周词云", true, true},
		{"#我的词云", "我的词云", true, false}, {"/个人词云", "我的词云", true, false},
		{"群聊周报", "音无群聊周报", true, true}, {"#本周群报", "音无群聊周报", true, true},
	} {
		if r.run(t, c, tc.cmd) != sdk.Stop {
			t.Fatalf("not handled %s", tc.cmd)
		}
		text := s.last()
		if !strings.Contains(text, tc.title) || !strings.Contains(text, "热词榜") || strings.Contains(text, "前日") != tc.past || strings.Contains(text, "群友") != tc.others {
			t.Fatalf("%s: %s", tc.cmd, text)
		}
		if tc.title == "音无群聊周报" && (!strings.Contains(text, "深夜修仙群") || !strings.Contains(text, "08  ") || !strings.Contains(text, "消息 3 条")) {
			t.Fatal(text)
		}
	}
	c.Render = &renderer{result: sdk.RenderOutcome{Err: errors.New("offline")}}
	r.run(t, c, "#本周群报")
	if !strings.Contains(s.last(), "热词榜") {
		t.Fatal("renderer error dropped fallback")
	}
}

func TestCooldownHelpAndEligibility(t *testing.T) {
	_, r, c, s, m := fixture(t)
	c.Event.MessageType = "private"
	r.run(t, c, "#本周群报")
	if !strings.Contains(s.last(), "请在群聊") {
		t.Fatal("private")
	}
	c.Event.MessageType = "group"
	c.Event.UserID = 1
	r.run(t, c, "机器人 游戏 开黑 周末 咖啡")
	c.Event.UserID = 3
	c.Config = settings{"enabled": "false"}
	r.run(t, c, "禁用 测试 游戏 电影 代码")
	if r.run(t, c, "今日词云") != sdk.Next {
		t.Fatal("disabled")
	}
	c.Config = nil
	r.run(t, c, "今日词云")
	if !strings.Contains(s.last(), "还差 5") {
		t.Fatal(s.last())
	}
	if r.run(t, c, "/我的词云") != sdk.Next || len(s.replies) != 2 {
		t.Fatal("cooldown did not cover aliases")
	}
	r.run(t, c, "#词云帮助")
	if !strings.Contains(s.last(), "本周群报") {
		t.Fatal(s.last())
	}
	c.Event.GroupID = 9
	if r.run(t, c, "群词云") != sdk.Stop {
		t.Fatal("cross-group cooldown")
	}
	c.Event.GroupID = 2
	m.now = m.now.Add(15 * time.Second)
	if r.run(t, c, "群词云") != sdk.Stop {
		t.Fatal("cooldown expired")
	}
}

func TestRenderedWeeklyAndDaily(t *testing.T) {
	_, r, c, s, _ := fixture(t)
	c.Config = settings{"cooldown_seconds": "0"}
	pic := image.NewRGBA(image.Rect(0, 0, 400, 320))
	_, _ = rand.New(rand.NewSource(1)).Read(pic.Pix)
	var buf bytes.Buffer
	if err := png.Encode(&buf, pic); err != nil || buf.Len() <= 256<<10 {
		t.Fatal("bad large PNG fixture")
	}
	renderer := &renderer{result: sdk.RenderOutcome{Image: &sdk.RenderImage{Data: buf.Bytes()}}}
	c.Render = renderer
	r.run(t, c, "绝区零 steam rust go fps 音乐 咖啡 机器人 音无")
	for _, command := range []string{"本周群报", "今日词云"} {
		r.run(t, c, command)
		req := renderer.req
		o := req.Options
		if o.Width != 760 || o.DeviceScaleFactor != 2 || o.WaitSelector != "#ready" || o.CaptureSelector != ".card" || o.WaitUntil != sdk.WaitDocumentStable || !o.OmitBackground {
			t.Fatalf("render options: %+v", o)
		}
		n, bars := 5, 0
		if command == "本周群报" {
			n, bars = 8, 24
		}
		if strings.Count(req.HTML, `class="row"`) != n || strings.Count(req.HTML, `width="17"`) != bars || !strings.Contains(req.HTML, "textLength=") || strings.Contains(req.HTML, "ZgotmplZ") {
			t.Error("missing chart or rows")
		}
		payload, format, err := pluginkit.DecodeCardBytes(s.replies[len(s.replies)-1])
		if err != nil || len(payload) > 256<<10 || format != "jpeg" {
			t.Fatalf("compression %d %s %v", len(payload), format, err)
		}
	}
}

func TestConcurrentAcceptAndDrain(t *testing.T) {
	p, r, c, _, m := fixture(t)
	c.Event.Message = []sdk.Segment{sdk.Text("游戏 游戏")}
	var wg sync.WaitGroup
	for i := 0; i < 128; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = r.accept(context.Background(), c) }()
	}
	wg.Wait()
	if err := p.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if p.dropped.Load() != 0 {
		t.Fatal("unexpected dropped events")
	}
	for _, user := range []int64{0, 3} {
		x, err := (scope{1, 2}).report(context.Background(), m, m.now, user, 1, nil)
		if err != nil || x.Messages != 128 || len(x.Words) != 1 || x.Words[0].Count != 256 {
			t.Fatalf("incomplete drain: %+v %v", x, err)
		}
	}
}

// Model a slow backend without depending on scheduler speed or sleeps.
type pausedStore struct {
	sdk.KVStore
	entered chan struct{}
	resume  chan struct{}
	once    sync.Once
}

func (s *pausedStore) Get(ctx context.Context, key string) ([]byte, error) {
	s.once.Do(func() { close(s.entered) })
	select {
	case <-s.resume:
		return s.KVStore.Get(ctx, key)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestBoundedAcceptUnderBackpressure(t *testing.T) {
	p, r, c, _, m := fixture(t)
	slow := &pausedStore{KVStore: m, entered: make(chan struct{}), resume: make(chan struct{})}
	c.Store = slow
	c.Event.Message = []sdk.Segment{sdk.Text("话题")}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	defer close(slow.resume)
	_, _ = r.accept(ctx, c)
	select {
	case <-slow.entered:
	case <-ctx.Done():
		t.Fatal("worker did not start")
	}
	for i := 0; i < cap(p.queues[0])+1; i++ {
		if decision, err := r.accept(ctx, c); err != nil || decision != sdk.AcceptNextPlugin {
			t.Fatal("backpressure blocked dispatch")
		}
	}
	if p.dropped.Load() != 1 {
		t.Fatalf("drops %d", p.dropped.Load())
	}
}

func TestConcurrentGenerationClaim(t *testing.T) {
	_, r, c, _, m := fixture(t)
	record(t, m, delta{scope{1, 2}, 3, m.now, counts{"活动": 2, "卡池": 1, "联机": 1, "组队": 1, "游戏": 1}})
	c.Event.Message = []sdk.Segment{sdk.Text("#本周群报")}
	results := make(chan sdk.Result, 16)
	for i := 0; i < cap(results); i++ {
		go func() {
			local := *c
			local.Sender = &sender{}
			res, err := r.handle(context.Background(), &local)
			if err != nil {
				t.Error(err)
			}
			results <- res
		}()
	}
	sent := 0
	for i := 0; i < cap(results); i++ {
		if <-results == sdk.Stop {
			sent++
		}
	}
	if sent != 1 {
		t.Fatalf("sent %d duplicate reports", sent)
	}
}
