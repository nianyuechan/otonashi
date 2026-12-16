package speech

// plugin_test.go proves the Accept contract, the achievement unlock path and
// the shared #查看原图 receipt.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

var testNow = time.Date(2026, 12, 14, 10, 30, 0, 0, time.UTC)

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// newTestPlugin builds the concrete plugin with parsed cards and achievements,
// so a handler test does not depend on Register having run elsewhere.
func newTestPlugin(t *testing.T, opts Options) *speechPlugin {
	t.Helper()
	if opts.Now == nil {
		opts.Now = fixedNow(testNow)
	}
	// Pin the zone to the fixture's own zone so the suite is stable on a host
	// whose time.Local is not UTC.
	if opts.Location == nil {
		opts.Location = testNow.Location()
	}
	if opts.Logger == nil {
		opts.Logger = quietLogger()
	}
	plugin, ok := New(opts).(*speechPlugin)
	if !ok {
		t.Fatal("New did not return *speechPlugin")
	}
	cards, err := parseCards()
	if err != nil {
		t.Fatalf("parseCards: %v", err)
	}
	plugin.cards = cards
	defs, err := loadBuiltinAchievements()
	if err != nil {
		t.Fatalf("loadBuiltinAchievements: %v", err)
	}
	plugin.achievements = defs
	return plugin
}

type fakeRouter struct {
	rules  []sdk.Rule
	accept sdk.AcceptFunc
	tasks  int
}

func (r *fakeRouter) Rule(rule sdk.Rule, _ sdk.HandlerFunc) error {
	r.rules = append(r.rules, rule)
	return nil
}

func (r *fakeRouter) Accept(fn sdk.AcceptFunc) error {
	r.accept = fn
	return nil
}

func (r *fakeRouter) Task(sdk.Task, sdk.TaskFunc) error {
	r.tasks++
	return nil
}

func TestRegisterInstallsEveryRuleOnce(t *testing.T) {
	plugin := newTestPlugin(t, Options{})
	router := &fakeRouter{}
	if err := plugin.Register(router); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if router.accept == nil {
		t.Fatal("Register installed no accept hook")
	}
	if len(router.rules) < 17 {
		t.Fatalf("rules = %d, want at least 17", len(router.rules))
	}
	seen := map[string]bool{}
	for _, rule := range router.rules {
		if seen[rule.ID] {
			t.Fatalf("duplicate rule id %q", rule.ID)
		}
		seen[rule.ID] = true
		if rule.Event != "message" || rule.Pattern == "" {
			t.Fatalf("rule %q is incomplete: %+v", rule.ID, rule)
		}
	}
	if !seen["speech.rank"] || !seen["speech.origin"] {
		t.Fatalf("missing rules: %v", seen)
	}
	// The descriptor is what the manager sorts and gates on.
	descriptor := plugin.Descriptor()
	if descriptor.ID != PluginID || descriptor.Priority != Priority || descriptor.Version != Version {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	caps := map[sdk.Capability]bool{}
	for _, capability := range descriptor.Capabilities {
		caps[capability] = true
	}
	if !caps[sdk.CapabilityMessages] || !caps[sdk.CapabilityStorage] || !caps[sdk.CapabilityRender] {
		t.Fatalf("capabilities = %v", descriptor.Capabilities)
	}
	if schema := plugin.ConfigSchema(); len(schema.Fields) == 0 {
		t.Fatal("ConfigSchema is empty")
	}
}

func TestAcceptRecordsAndAlwaysContinues(t *testing.T) {
	store := newMemStore()
	sender := &fakeSender{}
	plugin := newTestPlugin(t, Options{})
	event := newEvent(testEvent{Segments: textEvent("今天也在水群"), Nickname: "甲", Card: "群名片甲"})
	ctx := newContextWith(sender, store, event)
	for index := 0; index < 3; index++ {
		decision, err := plugin.accept(context.Background(), ctx)
		if err != nil || decision != sdk.AcceptNextPlugin {
			t.Fatalf("accept = %v,%v want AcceptNextPlugin", decision, err)
		}
	}
	var stats UserStats
	if err := json.Unmarshal(store.raw(t, userKey(10001, 20002, 30003)), &stats); err != nil {
		t.Fatalf("read stats: %v", err)
	}
	if stats.Total != 3 || stats.Nickname != "群名片甲" {
		t.Fatalf("stats = %+v", stats)
	}
	if stats.ActiveDays != 1 {
		t.Fatalf("active days = %d, want 1 for one calendar day", stats.ActiveDays)
	}
	if len(groupMembers(context.Background(), ctx, 10001, 20002)) != 1 {
		t.Fatal("member index was not created")
	}
	if sender.lastText() != "" {
		t.Fatalf("accept sent %q, want silence", sender.lastText())
	}
}

func TestAcceptHonoursDisabledSwitch(t *testing.T) {
	store := newMemStore()
	plugin := newTestPlugin(t, Options{})
	ctx := newContextWith(&fakeSender{}, store, newEvent(testEvent{Segments: textEvent("hi")}))
	ctx.Config = fakeConfig{"record_message": json.RawMessage("false")}
	if decision, err := plugin.accept(context.Background(), ctx); err != nil || decision != sdk.AcceptNextPlugin {
		t.Fatalf("accept = %v,%v", decision, err)
	}
	if len(store.keys()) != 0 {
		t.Fatalf("disabled plugin wrote %v", store.keys())
	}
}

func TestAcceptSurvivesStoreFailure(t *testing.T) {
	plugin := newTestPlugin(t, Options{})
	failing := &failingStore{err: errors.New("boom")}
	ctx := newContextWith(&fakeSender{}, failing, newEvent(testEvent{Segments: textEvent("hi")}))
	if decision, err := plugin.accept(context.Background(), ctx); err != nil || decision != sdk.AcceptNextPlugin {
		t.Fatalf("accept = %v,%v", decision, err)
	}
}

type failingStore struct{ err error }

func (s *failingStore) Get(context.Context, string) ([]byte, error) { return nil, s.err }
func (s *failingStore) Set(context.Context, string, []byte, time.Duration) error {
	return s.err
}
func (s *failingStore) SetNX(context.Context, string, []byte, time.Duration) (bool, error) {
	return false, s.err
}
func (s *failingStore) CompareAndSwap(context.Context, string, []byte, []byte, time.Duration) (bool, error) {
	return false, s.err
}
func (s *failingStore) Delete(context.Context, string) error { return s.err }

func TestAcceptUnlocksAchievementAndNotifiesOnce(t *testing.T) {
	store := newMemStore()
	sender := &fakeSender{}
	plugin := newTestPlugin(t, Options{})
	event := newEvent(testEvent{UserID: 40004, Segments: textEvent("第一句"), Nickname: "乙"})
	ctx := newContextWith(sender, store, event)
	ctx.Config = fakeConfig{"only_notify_rare": json.RawMessage("false")}
	if _, err := plugin.accept(context.Background(), ctx); err != nil {
		t.Fatalf("accept: %v", err)
	}
	text := sender.lastText()
	if !strings.Contains(text, "初次开口") {
		t.Fatalf("notification = %q", text)
	}
	sender.mu.Lock()
	sender.outgoing = nil
	sender.mu.Unlock()
	if _, err := plugin.accept(context.Background(), ctx); err != nil {
		t.Fatalf("second accept: %v", err)
	}
	if got := sender.lastText(); got != "" {
		t.Fatalf("second message notified again: %q", got)
	}
	profile := profileOf(context.Background(), ctx, 10001, 20002, 40004)
	if _, done := profile.Unlocked["speech.first_word"]; !done {
		t.Fatalf("profile = %+v", profile)
	}
}

func TestAcceptRareFilterSuppressesCommonUnlocks(t *testing.T) {
	store := newMemStore()
	sender := &fakeSender{}
	plugin := newTestPlugin(t, Options{})
	ctx := newContextWith(sender, store, newEvent(testEvent{UserID: 50005, Segments: textEvent("第一句")}))
	if _, err := plugin.accept(context.Background(), ctx); err != nil {
		t.Fatalf("accept: %v", err)
	}
	if got := sender.lastText(); got != "" {
		t.Fatalf("common achievement notified despite only_notify_rare: %q", got)
	}
}

func TestOriginCommandNeedsProviderAndReceipt(t *testing.T) {
	store := newMemStore()
	sender := &fakeSender{}
	offline := newTestPlugin(t, Options{})
	event := newEvent(testEvent{Segments: textEvent("#查看原图")})
	ctx := newContextWith(sender, store, event)
	if result, err := offline.handleOrigin(context.Background(), ctx); err != nil || result != sdk.Next {
		t.Fatalf("origin without provider = %v,%v want Next", result, err)
	}
	// With a provider the command answers the shared receipt text.
	plugin := newTestPlugin(t, Options{BackgroundImageWithOrigin: func(context.Context, BackgroundImageRequest) BackgroundImage {
		return BackgroundImage{URI: testPNGDataURI(), Original: []byte("png"), OriginalMIME: "image/png"}
	}})
	if result, err := plugin.handleOrigin(context.Background(), ctx); err != nil || result != sdk.Stop {
		t.Fatalf("origin = %v,%v want Stop", result, err)
	}
	if got := sender.lastText(); !strings.Contains(got, "引用") {
		t.Fatalf("origin reply = %q", got)
	}
}

// firstImage returns the boxed base64 payload of the first image segment.
func firstImage(segments []sdk.Segment) (string, bool) {
	for _, segment := range segments {
		if segment.Type != "image" {
			continue
		}
		file, _ := segment.Data["file"].(string)
		const prefix = "base64://"
		if !strings.HasPrefix(file, prefix) {
			return "", false
		}
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(file, prefix))
		if err != nil {
			return "", false
		}
		return string(decoded), true
	}
	return "", false
}

func TestOriginReceiptRoundTrip(t *testing.T) {
	store := newMemStore()
	sender := &fakeSender{}
	renderer := &fakeRenderer{data: mustPNG(t)}
	original := []byte("original-bytes")
	plugin := newTestPlugin(t, Options{
		BackgroundImageWithOrigin: func(context.Context, BackgroundImageRequest) BackgroundImage {
			return BackgroundImage{URI: testPNGDataURI(), Original: original, OriginalMIME: "image/png"}
		},
	})
	board := newContextWith(sender, store, newEvent(testEvent{Segments: textEvent("#水群排行")}))
	board.Render = renderer
	store.seed(t, groupKey(10001, 20002), groupIndex{Users: []int64{30003}})
	store.seed(t, userKey(10001, 20002, 30003), UserStats{UserID: 30003, Nickname: "甲", Total: 4, TotalWords: 40, Weekly: map[string]CountWords{isoWeekKey(testNow): {Count: 4, Words: 40}}})
	if _, err := plugin.handleRank(context.Background(), board); err != nil {
		t.Fatalf("handleRank: %v", err)
	}
	sent := sender.messages()
	if len(sent) != 1 {
		t.Fatalf("messages = %d, want 1", len(sent))
	}
	if _, ok := firstImage(sent[0].Message); !ok {
		t.Fatalf("board reply has no image: %+v", sent[0].Message)
	}
	// The receipt must survive and answer the quoted command.
	reply := newEvent(testEvent{Segments: []sdk.Segment{
		{Type: "reply", Data: map[string]any{"id": "1"}},
		sdk.Text(" #查看原图"),
	}})
	quoted := newContextWith(sender, store, reply)
	if result, err := plugin.handleOrigin(context.Background(), quoted); err != nil || result != sdk.Stop {
		t.Fatalf("origin = %v,%v", result, err)
	}
	last := sender.messages()
	if len(last) != 2 {
		t.Fatalf("messages = %d, want 2", len(last))
	}
	payload, ok := firstImage(last[1].Message)
	if !ok {
		t.Fatalf("origin reply has no image: %+v", last[1].Message)
	}
	if !strings.Contains(payload, "original-bytes") {
		t.Fatalf("origin payload = %q, want the unscaled bytes", payload)
	}
}
