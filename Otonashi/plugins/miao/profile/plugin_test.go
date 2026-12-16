package profile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type profileTestRouter struct {
	rules    map[string]sdk.Rule
	handlers map[string]sdk.HandlerFunc
}

func (r *profileTestRouter) Rule(rule sdk.Rule, handler sdk.HandlerFunc) error {
	if r.rules == nil {
		r.rules = map[string]sdk.Rule{}
		r.handlers = map[string]sdk.HandlerFunc{}
	}
	r.rules[rule.ID] = rule
	r.handlers[rule.ID] = handler
	return nil
}
func (r *profileTestRouter) Accept(sdk.AcceptFunc) error       { return nil }
func (r *profileTestRouter) Task(sdk.Task, sdk.TaskFunc) error { return nil }

type profileTestProvider struct {
	data  map[string]any
	calls []Request
}

func (p *profileTestProvider) Profile(_ context.Context, request Request) (map[string]any, error) {
	p.calls = append(p.calls, request)
	return p.data, nil
}

type profileTestRenderer struct {
	requests []sdk.RenderRequest
}

func (r *profileTestRenderer) Render(_ context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	r.requests = append(r.requests, request)
	return sdk.RenderImage{Data: []byte{0xff, 0xd8, 0xff, 0xd9}, Width: 1, Height: 1, Format: "jpeg"}, nil
}
func (r *profileTestRenderer) RenderWithFallback(ctx context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	image, err := r.Render(ctx, request)
	return sdk.RenderOutcome{Image: &image, Err: err}
}

type profileTestSender struct {
	outgoing  []sdk.Outgoing
	messageID int64
}

// profileFailingRenderer forces the text fallback for binding-flow tests that
// assert the legacy text uid list rather than the rendered card.
type profileFailingRenderer struct{}

func (profileFailingRenderer) Render(context.Context, sdk.RenderRequest) (sdk.RenderImage, error) {
	return sdk.RenderImage{}, errors.New("render disabled in test")
}
func (r profileFailingRenderer) RenderWithFallback(ctx context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	_, err := r.Render(ctx, request)
	return sdk.RenderOutcome{Err: err}
}

func (s *profileTestSender) SendMessage(_ context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	s.outgoing = append(s.outgoing, outgoing)
	if s.messageID != 0 {
		return sdk.SendResult{MessageID: s.messageID}, nil
	}
	return sdk.SendResult{MessageID: 1}, nil
}
func (s *profileTestSender) DeleteMessage(context.Context, int64) error { return nil }

type profileTestStore struct {
	mu     sync.Mutex
	values map[string][]byte
}

func (s *profileTestStore) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.values[key]
	if !ok {
		return nil, sdk.ErrKeyNotFound
	}
	return append([]byte(nil), value...), nil
}
func (s *profileTestStore) Set(_ context.Context, key string, value []byte, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.values == nil {
		s.values = map[string][]byte{}
	}
	s.values[key] = append([]byte(nil), value...)
	return nil
}
func (s *profileTestStore) SetNX(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	if _, err := s.Get(ctx, key); err == nil {
		return false, nil
	} else if !errors.Is(err, sdk.ErrKeyNotFound) {
		return false, err
	}
	return true, s.Set(ctx, key, value, ttl)
}
func (s *profileTestStore) CompareAndSwap(ctx context.Context, key string, expectedOld, newValue []byte, ttl time.Duration) (bool, error) {
	current, err := s.Get(ctx, key)
	if errors.Is(err, sdk.ErrKeyNotFound) && expectedOld == nil {
		return true, s.Set(ctx, key, newValue, ttl)
	}
	if err != nil || string(current) != string(expectedOld) {
		return false, err
	}
	return true, s.Set(ctx, key, newValue, ttl)
}
func (s *profileTestStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, key)
	return nil
}

func TestProfilePluginRendersProviderDataAndCaches(t *testing.T) {
	root := writeProfilePluginResources(t)
	provider := &profileTestProvider{data: map[string]any{
		"data": map[string]any{"name": "胡桃", "costumeSplash": "/common/icon.webp", "imgs": map[string]any{"face": "/common/icon.webp"}},
	}}
	instance := New(Options{Provider: provider, ResourceRoot: root, CacheTTL: time.Hour})
	descriptor := instance.Descriptor()
	if descriptor.ID != PluginID || descriptor.Priority != Priority {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	for _, capability := range []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityRender, sdk.CapabilityStorage} {
		if !profileHasCapability(descriptor.Capabilities, capability) {
			t.Errorf("missing capability %q", capability)
		}
	}
	router := &profileTestRouter{}
	if err := instance.Register(router); err != nil {
		t.Fatal(err)
	}
	if rule := router.rules["miao.profile.detail"]; rule.ID != "miao.profile.detail" || rule.Pattern != profileRulePattern.String() {
		t.Fatalf("registered rule = %+v", rule)
	}
	if err := instance.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	store := &profileTestStore{}
	renderer := &profileTestRenderer{}
	sender := &profileTestSender{}
	newContext := func() *sdk.Context {
		return &sdk.Context{
			Event:   &sdk.Event{SelfID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group", Message: []sdk.Segment{sdk.Text("#胡桃面板100000000")}},
			Runtime: sdk.RuntimeContext{AccountID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group"},
			Sender:  sender, Render: renderer, Store: store,
		}
	}
	for call := 0; call < 2; call++ {
		result, err := router.handlers["miao.profile.detail"](context.Background(), newContext())
		if err != nil || result != sdk.Stop {
			t.Fatalf("handler %d result=%v error=%v", call, result, err)
		}
	}
	if len(provider.calls) != 1 {
		t.Fatalf("provider calls = %d, want one KV-backed load", len(provider.calls))
	}
	request := provider.calls[0]
	if request.Name != "胡桃" || request.UID != "100000000" || request.Mode != "profile" || request.AccountID != 10000 || request.UserID != 20000 || request.GroupID != 30000 {
		t.Fatalf("provider request = %+v", request)
	}
	if len(renderer.requests) != 1 {
		t.Fatalf("render calls = %d, want one cold render and one final-image cache hit", len(renderer.requests))
	}
	options := renderer.requests[0].Options
	if options.Width != 700 || options.Height <= 0 || options.DeviceScaleFactor != 2 || !options.OmitBackground || options.WaitUntil != sdk.WaitDocumentStable || options.WaitSelector != "#ready" || options.ImageFormat != "png" {
		t.Fatalf("render options = %+v", options)
	}
	for _, want := range []string{"OTONASHI · 音无", "胡桃", "data:image/webp;base64,"} {
		if !strings.Contains(renderer.requests[0].HTML, want) {
			t.Errorf("render HTML misses %q", want)
		}
	}
	if len(sender.outgoing) != 2 {
		t.Fatalf("replies = %d", len(sender.outgoing))
	}
	segment := sender.outgoing[0].Message[0]
	if segment.Type != "image" || !strings.HasPrefix(segment.Data["file"].(string), "base64://") {
		t.Fatalf("reply segment = %+v", segment)
	}
	var cached map[string]any
	for _, value := range store.values {
		if err := json.Unmarshal(value, &cached); err == nil && cached["data"] != nil {
			return
		}
	}
	t.Fatal("provider data was not stored in the plugin KV cache")
}

type profileBlockingProvider struct {
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
}

func (p *profileBlockingProvider) Profile(context.Context, Request) (map[string]any, error) {
	if p.calls.Add(1) == 1 {
		close(p.started)
		<-p.release
	}
	return map[string]any{"data": map[string]any{"name": "胡桃"}}, nil
}

func TestProfilePluginCoalescesConcurrentLoads(t *testing.T) {
	provider := &profileBlockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	instance := New(Options{Provider: provider, CacheTTL: time.Hour}).(*plugin)
	store := &profileTestStore{}
	request := Request{Name: "胡桃", UID: "100000000", Mode: "profile", AccountID: 10000, UserID: 20000}
	firstDone := make(chan error, 1)
	go func() {
		_, err := instance.loadProfile(context.Background(), store, request)
		firstDone <- err
	}()
	<-provider.started
	secondDone := make(chan error, 1)
	go func() {
		_, err := instance.loadProfile(context.Background(), store, request)
		secondDone <- err
	}()
	select {
	case err := <-secondDone:
		t.Fatalf("second load completed before the shared upstream call: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(provider.release)
	for _, done := range []chan error{firstDone, secondDone} {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if calls := provider.calls.Load(); calls != 1 {
		t.Fatalf("upstream calls = %d, want 1", calls)
	}
}

type profileDetailTestProvider struct {
	data        map[string]any
	listData    map[string]any
	err         error
	detailCalls []Request
	listCalls   []Request
}

func (p *profileDetailTestProvider) Profile(_ context.Context, request Request) (map[string]any, error) {
	p.detailCalls = append(p.detailCalls, request)
	if p.err != nil {
		return nil, p.err
	}
	return p.data, nil
}

func (p *profileDetailTestProvider) ProfileList(_ context.Context, request Request) (map[string]any, error) {
	p.listCalls = append(p.listCalls, request)
	return p.listData, nil
}

func newProfileDetailHarness(t *testing.T, provider *profileDetailTestProvider) (*profileTestRouter, *profileTestStore, *profileTestRenderer) {
	t.Helper()
	return newProfileDetailHarnessWithOptions(t, provider, Options{})
}

func newProfileDetailHarnessWithOptions(t *testing.T, provider *profileDetailTestProvider, options Options) (*profileTestRouter, *profileTestStore, *profileTestRenderer) {
	t.Helper()
	root := writeProfilePluginResources(t)
	writePublicCharacterCatalog(t, root, "gs", `{"10000052":{"name":"雷电将军","abbr":"雷神"}}`)
	writePublicCharacterCatalog(t, root, "sr", `{"1407":{"name":"遐蝶"}}`)
	writeCharacterAlias(t, root, "gs", `export const alias = { 雷电将军: 'Raiden,将军' }`)
	writeCharacterAlias(t, root, "sr", `export const alias = { 遐蝶: '瑕蝶,蝶' }`)
	options.Provider = provider
	options.ResourceRoot = root
	options.CacheTTL = time.Hour
	instance := New(options)
	router := &profileTestRouter{}
	if err := instance.Register(router); err != nil {
		t.Fatal(err)
	}
	if err := instance.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return router, &profileTestStore{}, &profileTestRenderer{}
}

func profileOutgoingText(sender *profileTestSender) string {
	var builder strings.Builder
	for _, outgoing := range sender.outgoing {
		for _, segment := range outgoing.Message {
			if value, ok := segment.Data["text"].(string); ok {
				builder.WriteString(value)
			}
		}
	}
	return builder.String()
}

// TestProfileDetailUsesBoundUIDWhenCommandOmitsIt covers the everyday flow the
// original bots support: "#雷电将军面板" without a uid must resolve the
// character's game first and then use the sender's current binding.
func TestProfileDetailUsesBoundUIDWhenCommandOmitsIt(t *testing.T) {
	provider := &profileDetailTestProvider{data: map[string]any{
		"data": map[string]any{"name": "雷电将军", "imgs": map[string]any{"icon": "/common/icon.webp"}},
	}}
	router, store, renderer := newProfileDetailHarness(t, provider)
	store.values = map[string][]byte{
		profileBindingStoreKey("gs", 10000, 20000): profileBinding{UIDs: []string{"100000001"}}.encode(),
		profileBindingStoreKey("sr", 10000, 20000): profileBinding{UIDs: []string{"100000002"}}.encode(),
	}
	send := func(text string) (*profileTestSender, sdk.Result, error) {
		sender := &profileTestSender{}
		result, err := router.handlers["miao.profile.detail"](context.Background(), &sdk.Context{
			Event:   &sdk.Event{SelfID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group", Message: []sdk.Segment{sdk.Text(text)}},
			Runtime: sdk.RuntimeContext{AccountID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group"},
			Sender:  sender, Render: renderer, Store: store,
		})
		return sender, result, err
	}
	for _, testCase := range []struct{ text, uid, game string }{
		{"#雷电将军面板", "100000001", "gs"},
		{"#遐蝶面板", "100000002", "sr"},
	} {
		if _, result, err := send(testCase.text); err != nil || result != sdk.Stop {
			t.Fatalf("%q result=%v error=%v", testCase.text, result, err)
		}
	}
	if len(provider.detailCalls) != 2 {
		t.Fatalf("provider calls = %d, want one per bound game", len(provider.detailCalls))
	}
	for index, want := range []struct{ uid, game string }{{"100000001", "gs"}, {"100000002", "sr"}} {
		if got := provider.detailCalls[index]; got.UID != want.uid || got.Game != want.game {
			t.Fatalf("provider call %d = %+v, want uid=%s game=%s", index, got, want.uid, want.game)
		}
	}

	// Without a binding the sender gets the same prompt as the list command.
	unbound := &profileTestStore{}
	sender := &profileTestSender{}
	result, err := router.handlers["miao.profile.detail"](context.Background(), &sdk.Context{
		Event:   &sdk.Event{SelfID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group", Message: []sdk.Segment{sdk.Text("#雷电将军面板")}},
		Runtime: sdk.RuntimeContext{AccountID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group"},
		Sender:  sender, Render: renderer, Store: unbound,
	})
	if err != nil || result != sdk.Stop {
		t.Fatalf("unbound detail result=%v error=%v", result, err)
	}
	if len(provider.detailCalls) != 2 {
		t.Fatalf("unbound detail still queried the provider: %+v", provider.detailCalls)
	}
	if text := profileOutgoingText(sender); !strings.Contains(text, "请先发送【#绑定+你的UID】") {
		t.Fatalf("unbound detail reply = %q, want the bind prompt", text)
	}
}

// TestProfileRefreshInvalidatesCachedCharacterCards proves a refresh makes the
// cached single-character cards for the same uid stale immediately, while the
// read-only card itself stays shared across groups and users.
func TestProfileRefreshInvalidatesCachedCharacterCards(t *testing.T) {
	provider := &profileDetailTestProvider{
		data:     map[string]any{"data": map[string]any{"name": "雷电将军", "imgs": map[string]any{"icon": "/common/icon.webp"}}},
		listData: profileListCommandData(profileListCommandChar(1407, "遐蝶", 1)),
	}
	router, store, renderer := newProfileDetailHarness(t, provider)
	handle := func(id, text string, userID, groupID int64) {
		t.Helper()
		if _, err := router.handlers[id](context.Background(), &sdk.Context{
			Event:   &sdk.Event{SelfID: 10000, UserID: userID, GroupID: groupID, MessageType: "group", Message: []sdk.Segment{sdk.Text(text)}},
			Runtime: sdk.RuntimeContext{AccountID: 10000, UserID: userID, GroupID: groupID, MessageType: "group"},
			Sender:  &profileTestSender{}, Render: renderer, Store: store,
		}); err != nil {
			t.Fatal(err)
		}
	}
	handle("miao.profile.detail", "#雷电将军面板100000001", 20000, 30000)
	handle("miao.profile.detail", "#雷电将军面板100000001", 20000, 30000)
	if len(provider.detailCalls) != 1 {
		t.Fatalf("provider calls = %d, want the KV cache to serve the repeat", len(provider.detailCalls))
	}
	// The card belongs to the game uid, not to a group or user.
	handle("miao.profile.detail", "#雷电将军面板100000001", 20001, 30001)
	if len(provider.detailCalls) != 1 {
		t.Fatalf("another group re-fetched the same uid: %+v", provider.detailCalls)
	}
	handle("miao.profile.refresh", "#更新面板100000001", 20000, 30000)
	if len(provider.listCalls) != 1 {
		t.Fatalf("refresh calls = %d", len(provider.listCalls))
	}
	handle("miao.profile.detail", "#雷电将军面板100000001", 20000, 30000)
	if len(provider.detailCalls) != 2 {
		t.Fatalf("provider calls = %d, want the refreshed uid to bypass the old cache", len(provider.detailCalls))
	}
}

type profileTestArbiter struct {
	higher bool
	texts  []string
}

func (a *profileTestArbiter) ClaimsText(string) bool    { return false }
func (a *profileTestArbiter) ClaimsLiteral(string) bool { return false }
func (a *profileTestArbiter) ClaimsHigherPriority(text string) bool {
	a.texts = append(a.texts, text)
	return a.higher
}

func TestMiaoProfileOriginUsesSharedArbitration(t *testing.T) {
	provider := &profileDetailTestProvider{data: map[string]any{"data": map[string]any{"name": "雷电将军"}}}
	router, store, renderer := newProfileDetailHarness(t, provider)
	sender := &profileTestSender{}
	arbiter := &profileTestArbiter{higher: true}
	result, err := router.handlers["miao.profile.origin"](context.Background(), &sdk.Context{
		Event: &sdk.Event{
			SelfID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group", MessageID: -39001,
			Message: []sdk.Segment{sdk.Text("#查看原图")},
		},
		Runtime:  sdk.RuntimeContext{AccountID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group"},
		Sender:   sender,
		Render:   renderer,
		Store:    store,
		Commands: arbiter,
	})
	if err != nil || result != sdk.Stop {
		t.Fatalf("origin result=%v error=%v, want shared no-reply handling", result, err)
	}
	if len(sender.outgoing) != 1 || profileOutgoingText(sender) != pluginkit.OriginNoReplyText {
		t.Fatalf("origin replies = %+v", sender.outgoing)
	}
}

func TestMiaoProfileRulesYieldToHigherPriorityCommands(t *testing.T) {
	provider := &profileDetailTestProvider{
		data:     map[string]any{"data": map[string]any{"name": "雷电将军", "imgs": map[string]any{"icon": "/common/icon.webp"}}},
		listData: profileListCommandData(profileListCommandChar(1407, "遐蝶", 1)),
	}
	router, store, renderer := newProfileDetailHarness(t, provider)
	arbiter := &profileTestArbiter{higher: true}
	cases := []struct{ id, text string }{
		{"miao.profile.detail", "#雷电将军面板100000001"},
		{"miao.profile.list", "#面板列表100000001"},
		{"miao.profile.refresh", "#更新面板100000001"},
		{"miao.profile.bind", "#绑定100000001"},
		{"miao.profile.uid", "#uid"},
		{"miao.profile.uid_delete", "#删除uid1"},
		{"miao.profile.unbind", "#解绑"},
		{"miao.profile.help", "#面板帮助"},
	}
	for _, testCase := range cases {
		sender := &profileTestSender{}
		result, err := router.handlers[testCase.id](context.Background(), &sdk.Context{
			Event:    &sdk.Event{SelfID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group", Message: []sdk.Segment{sdk.Text(testCase.text)}},
			Runtime:  sdk.RuntimeContext{AccountID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group"},
			Sender:   sender,
			Render:   renderer,
			Store:    store,
			Commands: arbiter,
		})
		if err != nil || result != sdk.Next {
			t.Fatalf("%s %q result=%v error=%v, want to yield", testCase.id, testCase.text, result, err)
		}
		if len(sender.outgoing) != 0 {
			t.Fatalf("%s %q replied instead of yielding: %+v", testCase.id, testCase.text, sender.outgoing)
		}
	}
	if len(provider.detailCalls) != 0 || len(provider.listCalls) != 0 {
		t.Fatalf("yielded rules still queried the provider: %+v / %+v", provider.detailCalls, provider.listCalls)
	}
	if len(arbiter.texts) != len(cases) {
		t.Fatalf("arbiter saw %d texts, want %d", len(arbiter.texts), len(cases))
	}
}

func TestProfileDetailSkipsRankAndRejectsUnmigratedChange(t *testing.T) {
	provider := &profileDetailTestProvider{data: map[string]any{
		"data": map[string]any{"name": "雷电将军", "imgs": map[string]any{"icon": "/common/icon.webp"}},
	}}
	router, store, renderer := newProfileDetailHarness(t, provider)
	for _, text := range []string{"#雷电将军最高分"} {
		sender := &profileTestSender{}
		result, err := router.handlers["miao.profile.detail"](context.Background(), &sdk.Context{
			Event:   &sdk.Event{SelfID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group", Message: []sdk.Segment{sdk.Text(text)}},
			Runtime: sdk.RuntimeContext{AccountID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group"},
			Sender:  sender, Render: renderer, Store: store,
		})
		if err != nil || result != sdk.Next {
			t.Fatalf("%q result=%v error=%v, want to skip unmigrated branch", text, result, err)
		}
		if len(sender.outgoing) != 0 {
			t.Fatalf("%q replied on an unmigrated branch: %+v", text, sender.outgoing)
		}
	}

	sender := &profileTestSender{}
	result, err := router.handlers["miao.profile.detail"](context.Background(), &sdk.Context{
		Event:   &sdk.Event{SelfID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group", Message: []sdk.Segment{sdk.Text("#雷电将军面板换攻击沙")}},
		Runtime: sdk.RuntimeContext{AccountID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group"},
		Sender:  sender, Render: renderer, Store: store,
	})
	if err != nil || result != sdk.Stop {
		t.Fatalf("unmigrated change result=%v error=%v, want Stop with text", result, err)
	}
	if len(sender.outgoing) != 1 || len(sender.outgoing[0].Message) != 1 || sender.outgoing[0].Message[0].Type != "text" {
		t.Fatalf("unmigrated change reply = %+v", sender.outgoing)
	}
	if len(provider.detailCalls) != 0 {
		t.Fatalf("unmigrated branches queried the provider: %+v", provider.detailCalls)
	}
}

func TestProfileArtisModeUsesIndependentCache(t *testing.T) {
	provider := &profileDetailTestProvider{data: map[string]any{
		"uid": "100000001", "game": "gs", "data": map[string]any{"name": "雷电将军", "imgs": map[string]any{"icon": "/common/icon.webp"}},
		"artisDetail": map[string]any{"mark": "210.0", "markClass": "ACE", "artis": map[string]any{}},
	}}
	router, store, renderer := newProfileDetailHarness(t, provider)
	for _, text := range []string{"#雷电将军面板100000001", "#雷电将军圣遗物100000001", "#雷电将军圣遗物100000001"} {
		sender := &profileTestSender{}
		result, err := router.handlers["miao.profile.detail"](context.Background(), &sdk.Context{
			Event:   &sdk.Event{SelfID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group", Message: []sdk.Segment{sdk.Text(text)}},
			Runtime: sdk.RuntimeContext{AccountID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group"},
			Sender:  sender, Render: renderer, Store: store,
		})
		if err != nil || result != sdk.Stop {
			t.Fatalf("%q result=%v error=%v", text, result, err)
		}
	}
	if len(provider.detailCalls) != 2 || provider.detailCalls[0].Mode != "profile" || provider.detailCalls[1].Mode != "artis" {
		t.Fatalf("provider calls = %+v, want independent profile/artis loads", provider.detailCalls)
	}
	if len(renderer.requests) != 2 {
		t.Fatalf("render calls = %d, want the repeated artis query to hit the final-image cache", len(renderer.requests))
	}
}

func TestProfileDetailCanonicalizesAliasesAndSharesCache(t *testing.T) {
	provider := &profileDetailTestProvider{data: map[string]any{
		"data": map[string]any{"name": "雷电将军", "imgs": map[string]any{"icon": "/common/icon.webp"}},
	}}
	router, store, renderer := newProfileDetailHarness(t, provider)
	for _, text := range []string{"#雷神面板100000001", "#雷电将军面板100000001", "*瑕蝶面板100000002"} {
		sender := &profileTestSender{}
		result, err := router.handlers["miao.profile.detail"](context.Background(), &sdk.Context{
			Event:   &sdk.Event{SelfID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group", Message: []sdk.Segment{sdk.Text(text)}},
			Runtime: sdk.RuntimeContext{AccountID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group"},
			Sender:  sender, Render: renderer, Store: store,
		})
		if err != nil || result != sdk.Stop {
			t.Fatalf("%q result=%v error=%v", text, result, err)
		}
	}
	if len(provider.detailCalls) != 2 {
		t.Fatalf("provider calls = %d, want one shared GS load and one SR load: %+v", len(provider.detailCalls), provider.detailCalls)
	}
	if got := provider.detailCalls[0]; got.Name != "雷电将军" || got.Game != "gs" {
		t.Fatalf("canonical alias request = %+v", got)
	}
	if got := provider.detailCalls[1]; got.Name != "遐蝶" || got.Game != "sr" {
		t.Fatalf("star-rail alias request = %+v", got)
	}
}

func TestProfileDetailUnknownChatterYieldsWithoutErrorLog(t *testing.T) {
	var logs bytes.Buffer
	provider := &profileDetailTestProvider{}
	router, store, renderer := newProfileDetailHarnessWithOptions(t, provider, Options{
		Logger: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelError})),
	})
	sender := &profileTestSender{}
	result, err := router.handlers["miao.profile.detail"](context.Background(), &sdk.Context{
		Event:   &sdk.Event{SelfID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group", Message: []sdk.Segment{sdk.Text("#今天天气面板100000001")}},
		Runtime: sdk.RuntimeContext{AccountID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group"},
		Sender:  sender, Render: renderer, Store: store,
	})
	if err != nil || result != sdk.Next {
		t.Fatalf("unknown chatter result=%v error=%v, want silent Next", result, err)
	}
	if len(sender.outgoing) != 0 || len(provider.detailCalls) != 0 {
		t.Fatalf("unknown chatter replied or queried provider: %+v / %+v", sender.outgoing, provider.detailCalls)
	}
	if strings.Contains(logs.String(), "level=ERROR") {
		t.Fatalf("unknown chatter emitted ERROR: %s", logs.String())
	}
}

func TestProfileDetailPublicFailureRepliesWithShortGuide(t *testing.T) {
	provider := &profileDetailTestProvider{err: errors.New("public source unavailable")}
	router, store, renderer := newProfileDetailHarness(t, provider)
	sender := &profileTestSender{}
	result, err := router.handlers["miao.profile.detail"](context.Background(), &sdk.Context{
		Event:   &sdk.Event{SelfID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group", Message: []sdk.Segment{sdk.Text("#雷电将军面板100000001")}},
		Runtime: sdk.RuntimeContext{AccountID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group"},
		Sender:  sender, Render: renderer, Store: store,
	})
	if err != nil || result != sdk.Stop {
		t.Fatalf("public failure result=%v error=%v", result, err)
	}
	text := profileOutgoingText(sender)
	if !strings.Contains(text, "橱窗") || !strings.Contains(text, "稍后") || strings.Contains(text, "public source") {
		t.Fatalf("public failure reply = %q, want short user guide", text)
	}
}

func profileHasCapability(capabilities []sdk.Capability, wanted sdk.Capability) bool {
	for _, capability := range capabilities {
		if capability == wanted {
			return true
		}
	}
	return false
}

func writeProfilePluginResources(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"plugins/miao-plugin/resources/character/profile-detail.html": `{{extend elemLayout}}{{block 'main'}}<div class="icon" style="background-image:url({{_res_path}}{{data.imgs.icon}})"></div><span>{{data.name}}</span>{{/block}}`,
		"plugins/miao-plugin/resources/character/profile-list.html":   `{{extend elemLayout}}{{block 'main'}}<div class="title">#面板列表 UID:{{uid}}</div><div>{{servName}}</div><div>{{copyright}}</div>{{each chars char}}<span>{{char.abbr}}:{{char.isNew}}</span>{{/each}}{{/block}}`,
		"plugins/miao-plugin/resources/common/layout/elem.html":       `<!doctype html><html><head><link rel="stylesheet" href="{{_miao_path}}common/common.css"></head><body {{sys.scale}}><div id="container">{{block 'main'}}{{/block}}</div></body></html>`,
		"plugins/miao-plugin/resources/common/common.css":             `html,body{margin:0}.icon{width:32px;height:32px}`,
		"plugins/miao-plugin/resources/common/icon.webp":              "webp-fixture",
		"plugins/miao-plugin/resources/meta-gs/character/data.json":   `{"10000052":{"name":"雷电将军"},"10000046":{"name":"胡桃"}}`,
		"plugins/miao-plugin/resources/meta-sr/character/data.json":   `{"1407":{"name":"遐蝶"}}`,
	}
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}
