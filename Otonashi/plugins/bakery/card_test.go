package bakery

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"image"
	"image/color"
	"image/png"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type bakeryConfigView map[string]json.RawMessage

func (bakeryConfigView) Revision() uint64 { return 1 }
func (v bakeryConfigView) Get(key string) (json.RawMessage, bool) {
	raw, ok := v[key]
	if !ok {
		return nil, false
	}
	return append(json.RawMessage(nil), raw...), true
}

func bakeryConfig(enabled, usePicture bool) sdk.ConfigView {
	enabledRaw, _ := json.Marshal(enabled)
	pictureRaw, _ := json.Marshal(usePicture)
	return bakeryConfigView{"enabled": enabledRaw, "use_picture": pictureRaw}
}

type recordingStore struct {
	sdk.KVStore
	mu   sync.Mutex
	gets map[string]int
}

func (s *recordingStore) Get(ctx context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	s.gets[key]++
	s.mu.Unlock()
	return s.KVStore.Get(ctx, key)
}

func (s *recordingStore) resetGets() {
	s.mu.Lock()
	s.gets = map[string]int{}
	s.mu.Unlock()
}

func (s *recordingStore) getCount(key string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gets[key]
}

type bakerySender struct {
	mu       sync.Mutex
	messages []sdk.Outgoing
	nextID   int64
	fail     error
}

func (s *bakerySender) SendMessage(_ context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return sdk.SendResult{}, s.fail
	}
	s.nextID++
	s.messages = append(s.messages, outgoing)
	return sdk.SendResult{MessageID: s.nextID}, nil
}

func (*bakerySender) DeleteMessage(context.Context, int64) error { return nil }

func (s *bakerySender) snapshot() []sdk.Outgoing {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sdk.Outgoing(nil), s.messages...)
}

func (s *bakerySender) last() sdk.Outgoing {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.messages) == 0 {
		return sdk.Outgoing{}
	}
	return s.messages[len(s.messages)-1]
}

func (s *bakerySender) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = nil
}

type bakeryRenderer struct {
	mu       sync.Mutex
	requests []sdk.RenderRequest
	outcome  func(sdk.RenderRequest) sdk.RenderOutcome
	data     []byte
}

func (r *bakeryRenderer) Render(_ context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	r.RenderWithFallback(context.Background(), request)
	return sdk.RenderImage{Data: bakeryPNG(), Width: request.Options.Width, Height: request.Options.Height, Format: "png"}, nil
}

func (r *bakeryRenderer) RenderWithFallback(_ context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	r.mu.Lock()
	r.requests = append(r.requests, request)
	outcome := r.outcome
	data := r.data
	r.mu.Unlock()
	if outcome != nil {
		return outcome(request)
	}
	if len(data) == 0 {
		data = bakeryPNG()
	}
	return sdk.RenderOutcome{Image: &sdk.RenderImage{Data: append([]byte(nil), data...), Width: request.Options.Width, Height: request.Options.Height, Format: "png"}}
}

func (r *bakeryRenderer) snapshot() []sdk.RenderRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]sdk.RenderRequest(nil), r.requests...)
}

func bakeryPNG() []byte {
	picture := image.NewRGBA(image.Rect(0, 0, 4, 4))
	picture.Set(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	var buffer bytes.Buffer
	_ = png.Encode(&buffer, picture)
	return buffer.Bytes()
}

func bakeryNoisyPNG(width, height int) []byte {
	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	state := uint32(2463534242)
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			state ^= state << 13
			state ^= state >> 17
			state ^= state << 5
			picture.SetRGBA(x, y, color.RGBA{R: uint8(state), G: uint8(state >> 8), B: uint8(state >> 16), A: 255})
		}
	}
	var buffer bytes.Buffer
	_ = png.Encode(&buffer, picture)
	return buffer.Bytes()
}

type bakeryRouter struct {
	rules    []sdk.Rule
	handlers map[string]sdk.HandlerFunc
}

func newBakeryRouter() *bakeryRouter {
	return &bakeryRouter{handlers: map[string]sdk.HandlerFunc{}}
}

func (r *bakeryRouter) Rule(rule sdk.Rule, handler sdk.HandlerFunc) error {
	r.rules = append(r.rules, rule)
	r.handlers[rule.ID] = handler
	return nil
}

func (*bakeryRouter) Accept(sdk.AcceptFunc) error       { return nil }
func (*bakeryRouter) Task(sdk.Task, sdk.TaskFunc) error { return nil }

type bakeryHighArbiter struct{}

func (bakeryHighArbiter) ClaimsText(string) bool           { return true }
func (bakeryHighArbiter) ClaimsLiteral(string) bool        { return true }
func (bakeryHighArbiter) ClaimsHigherPriority(string) bool { return true }

type bakeryEnv struct {
	t         *testing.T
	now       time.Time
	account   int64
	user      int64
	group     int64
	store     *recordingStore
	sender    *bakerySender
	renderer  *bakeryRenderer
	router    *bakeryRouter
	p         plugin
	bgReq     []BackgroundImageRequest
	bg        BackgroundImage
	bgEnabled bool
}

func newBakeryEnv(t *testing.T) *bakeryEnv {
	t.Helper()
	env := &bakeryEnv{
		t:        t,
		now:      time.Unix(2000, 0),
		account:  9001,
		user:     3001,
		group:    7001,
		store:    &recordingStore{KVStore: storage.NewMemory().Scope(PluginID), gets: map[string]int{}},
		sender:   &bakerySender{},
		renderer: &bakeryRenderer{},
		router:   newBakeryRouter(),
	}
	env.p = NewWithOptions(Options{
		Now: func() time.Time { return env.now },
		BackgroundImageWithOrigin: func(_ context.Context, request BackgroundImageRequest) BackgroundImage {
			env.bgReq = append(env.bgReq, request)
			if env.bgEnabled {
				return env.bg
			}
			return BackgroundImage{}
		},
	}).(plugin)
	if err := env.p.Register(env.router); err != nil {
		t.Fatalf("Register: %v", err)
	}
	return env
}

func (e *bakeryEnv) contextFor(user int64, text string, cfg sdk.ConfigView, card, nickname string) *sdk.Context {
	event := &sdk.Event{
		SelfID: e.account, MessageType: "group", GroupID: e.group, UserID: user,
		Message: []sdk.Segment{sdk.Text(text)},
		Sender:  sdk.SenderInfo{UserID: user, Card: card, Nickname: nickname},
	}
	return &sdk.Context{
		Event:   event,
		Sender:  e.sender,
		Store:   e.store,
		Render:  e.renderer,
		Config:  cfg,
		Runtime: sdk.RuntimeContext{AccountID: e.account, GroupID: e.group, UserID: user, MessageType: "group"},
	}
}

func (e *bakeryEnv) context(text string, cfg sdk.ConfigView) *sdk.Context {
	return e.contextFor(e.user, text, cfg, "", "")
}

func (e *bakeryEnv) privateContext(user int64, text string, cfg sdk.ConfigView) *sdk.Context {
	event := &sdk.Event{
		SelfID: e.account, MessageType: "private", UserID: user,
		Message: []sdk.Segment{sdk.Text(text)},
	}
	return &sdk.Context{
		Event:   event,
		Sender:  e.sender,
		Store:   e.store,
		Render:  e.renderer,
		Config:  cfg,
		Runtime: sdk.RuntimeContext{AccountID: e.account, UserID: user, MessageType: "private"},
	}
}

func (e *bakeryEnv) quoteContext(messageID, user, group int64, text string) *sdk.Context {
	messageType := "group"
	if group <= 0 {
		messageType = "private"
	}
	event := &sdk.Event{
		SelfID: e.account, MessageType: messageType, GroupID: group, UserID: user,
		Message: []sdk.Segment{sdk.Reply(messageID), sdk.Text(text)},
	}
	return &sdk.Context{
		Event:   event,
		Sender:  e.sender,
		Store:   e.store,
		Render:  e.renderer,
		Config:  bakeryConfig(true, true),
		Runtime: sdk.RuntimeContext{AccountID: e.account, GroupID: group, UserID: user, MessageType: messageType},
	}
}

func (e *bakeryEnv) call(id string, ctx *sdk.Context) (sdk.Result, error) {
	handler := e.router.handlers[id]
	if handler == nil {
		e.t.Fatalf("missing handler %s", id)
	}
	return handler(context.Background(), ctx)
}

func (e *bakeryEnv) shop(text string, cfg sdk.ConfigView) (sdk.Result, error) {
	return e.call("bakery.shop", e.context(text, cfg))
}

func (e *bakeryEnv) bag(user int64) (inventory, []byte) {
	e.t.Helper()
	raw, err := e.store.KVStore.Get(context.Background(), bagKey(e.account, e.group, user))
	if err != nil {
		return inventory{}, nil
	}
	var x inventory
	if json.Unmarshal(raw, &x) != nil {
		e.t.Fatalf("bag is not JSON: %s", raw)
	}
	return x, raw
}

func (e *bakeryEnv) seedBag(user int64, x inventory) {
	e.t.Helper()
	raw, err := json.Marshal(x)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.store.KVStore.Set(context.Background(), bagKey(e.account, e.group, user), raw, bagTTL); err != nil {
		e.t.Fatal(err)
	}
}

func (e *bakeryEnv) seedBoard(b board) {
	e.t.Helper()
	raw, err := json.Marshal(b)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.store.KVStore.Set(context.Background(), boardKey(e.account, e.group), raw, boardTTL); err != nil {
		e.t.Fatal(err)
	}
}

func bakeryOutgoingText(out sdk.Outgoing) string {
	var builder strings.Builder
	for _, segment := range out.Message {
		if segment.Type == "text" {
			if text, ok := segment.Data["text"].(string); ok {
				builder.WriteString(text)
			}
		}
	}
	return builder.String()
}

func bakeryOutgoingImage(t *testing.T, out sdk.Outgoing) []byte {
	t.Helper()
	for _, segment := range out.Message {
		if segment.Type == "image" {
			decoded, _, err := pluginkit.DecodeCardBytes(segment)
			if err != nil {
				t.Fatalf("DecodeCardBytes: %v", err)
			}
			return decoded
		}
	}
	return nil
}

func bakeryImageSegment(t *testing.T, out sdk.Outgoing) sdk.Segment {
	t.Helper()
	for _, segment := range out.Message {
		if segment.Type == "image" {
			return segment
		}
	}
	t.Fatalf("no image segment in %+v", out.Message)
	return sdk.Segment{}
}

func TestDescriptorConfigSchemaAndOptions(t *testing.T) {
	p := New()
	descriptor := p.Descriptor()
	if descriptor.ID != "bakery" || descriptor.Priority != 48 {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	caps := map[sdk.Capability]bool{}
	for _, capability := range descriptor.Capabilities {
		caps[capability] = true
	}
	if len(descriptor.Capabilities) != 3 || !caps[sdk.CapabilityMessages] || !caps[sdk.CapabilityRender] || !caps[sdk.CapabilityStorage] {
		t.Fatalf("capabilities = %v, want messages/render/storage", descriptor.Capabilities)
	}
	schema := p.(sdk.ConfigSchemaProvider).ConfigSchema()
	if err := schema.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(schema.Fields) != 2 || schema.Fields[0].Key != "enabled" || schema.Fields[0].Title != "启用" ||
		schema.Fields[1].Key != "use_picture" || schema.Fields[1].Title != "图片卡片" ||
		schema.Fields[0].Default != true || schema.Fields[1].Default != true ||
		schema.Fields[0].Kind != sdk.ConfigFieldBool || schema.Fields[1].Kind != sdk.ConfigFieldBool {
		t.Fatalf("schema fields = %+v", schema.Fields)
	}
	pl := NewWithOptions(Options{}).(plugin)
	if pl.now == nil || pl.backgroundOrigin != nil {
		t.Fatalf("zero options plugin = %+v", pl)
	}
	if pl.currentNow().IsZero() {
		t.Fatal("fallback clock returned zero")
	}
}

func TestRegisterRulesAndOriginArbitration(t *testing.T) {
	env := newBakeryEnv(t)
	if len(env.router.rules) != 2 {
		t.Fatalf("rules = %+v", env.router.rules)
	}
	ids := map[string]string{}
	for _, rule := range env.router.rules {
		ids[rule.ID] = rule.Pattern
		if rule.Event != "message" || rule.Permission != sdk.PermissionAll || rule.Description == "" {
			t.Fatalf("rule %s = %+v", rule.ID, rule)
		}
	}
	if ids["bakery.origin"] != pluginkit.OriginPattern || !strings.Contains(ids["bakery.shop"], "买面包") {
		t.Fatalf("rule patterns = %+v", ids)
	}
	shopPattern := regexp.MustCompile(ids["bakery.shop"])
	for _, command := range []string{"#买面包", "#啃面包", "#吃面包", "#面包帮助", "#面包商店", "#面包记录", "#面包排行"} {
		if !shopPattern.MatchString(command) {
			t.Fatalf("shop pattern does not match %q", command)
		}
	}
	if shopPattern.MatchString("#查看原图") {
		t.Fatal("shop pattern unexpectedly matches the origin command")
	}

	env.bgEnabled = true
	env.sender.clear()
	originCtx := env.context("#查看原图", bakeryConfig(true, true))
	originCtx.Commands = bakeryHighArbiter{}
	result, err := env.call("bakery.origin", originCtx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("origin = %v, %v; want Stop", result, err)
	}
	if got := bakeryOutgoingText(env.sender.last()); got != pluginkit.OriginNoReplyText {
		t.Fatalf("origin guidance = %q", got)
	}

	// Plain New() has no background provider so origin yields silently.
	plain := New().(plugin)
	plainRouter := newBakeryRouter()
	if err := plain.Register(plainRouter); err != nil {
		t.Fatal(err)
	}
	plainSender := &bakerySender{}
	plainCtx := &sdk.Context{
		Event:   &sdk.Event{SelfID: 9001, GroupID: 7001, UserID: 3001, Message: []sdk.Segment{sdk.Text("#查看原图")}},
		Sender:  plainSender,
		Store:   storage.NewMemory().Scope(PluginID),
		Runtime: sdk.RuntimeContext{AccountID: 9001, GroupID: 7001},
		Config:  bakeryConfig(true, true),
	}
	result, err = plainRouter.handlers["bakery.origin"](context.Background(), plainCtx)
	if err != nil || result != sdk.Next || len(plainSender.snapshot()) != 0 {
		t.Fatalf("origin without provider = %v, %v msgs=%d", result, err, len(plainSender.snapshot()))
	}

	// Shop yields to a higher priority claim before any side effect.
	env.sender.clear()
	highCtx := env.context("#买面包", bakeryConfig(true, true))
	highCtx.Commands = bakeryHighArbiter{}
	result, err = env.call("bakery.shop", highCtx)
	if err != nil || result != sdk.Next || len(env.sender.snapshot()) != 0 || len(env.renderer.snapshot()) != 0 {
		t.Fatalf("higher-priority shop = %v, %v", result, err)
	}
}

func TestBuyEatPureTextSnapshotAndCompatibility(t *testing.T) {
	env := newBakeryEnv(t)
	env.now = time.Unix(200, 0)
	// Card takes precedence and is sanitised (control, bidi, whitespace, card).
	buyCtx := env.contextFor(env.user, "#买面包", bakeryConfig(true, true), " 阿​甲 ‮ 测试 ", "别称")
	result, err := env.call("bakery.shop", buyCtx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("buy = %v, %v", result, err)
	}
	if got := bakeryOutgoingText(env.sender.last()); !strings.Contains(got, "刚出炉的面包") {
		t.Fatalf("buy reply = %q", got)
	}
	if len(env.sender.last().Message) != 1 || env.sender.last().Message[0].Type != "text" {
		t.Fatalf("buy must be a pure text reply: %+v", env.sender.last().Message)
	}
	if len(env.renderer.snapshot()) != 0 {
		t.Fatal("buy triggered renderer")
	}
	x, raw := env.bag(env.user)
	if x.Name != "阿甲 测试" || x.Next != 230 || x.Owned < 1 || x.Owned > 10 {
		t.Fatalf("bag after buy = %+v (raw=%s)", x, raw)
	}
	if !bytes.Contains(raw, []byte(`"name":"阿甲 测试"`)) {
		t.Fatalf("raw bag lacks name snapshot: %s", raw)
	}

	// Board JSON remains map[int64]int.
	boardRaw, err := env.store.KVStore.Get(context.Background(), boardKey(env.account, env.group))
	if err != nil {
		t.Fatal(err)
	}
	var plainBoard map[int64]int
	if err := json.Unmarshal(boardRaw, &plainBoard); err != nil || plainBoard[env.user] != x.Owned {
		t.Fatalf("board map[int64]int = %v err=%v raw=%s", plainBoard, err, boardRaw)
	}

	// Immediate rebuy keeps cooldown and text semantics.
	env.sender.clear()
	result, err = env.call("bakery.shop", env.contextFor(env.user, "#买面包", bakeryConfig(true, true), "新名字", ""))
	if err != nil || result != sdk.Stop {
		t.Fatalf("cooldown buy = %v, %v", result, err)
	}
	if got := bakeryOutgoingText(env.sender.last()); !strings.Contains(got, "面包还在烤") || !strings.Contains(got, "30 秒后") {
		t.Fatalf("cooldown reply = %q", got)
	}
	if after, _ := env.bag(env.user); after.Owned != x.Owned || after.Name != "阿甲 测试" {
		t.Fatalf("cooldown buy mutated bag: %+v", after)
	}

	// Eating updates the nickname snapshot from Nickname when Card is empty.
	env.sender.clear()
	eatCtx := env.contextFor(env.user, "#吃面包", bakeryConfig(true, true), " ", "昵称乙")
	result, err = env.call("bakery.shop", eatCtx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("eat = %v, %v", result, err)
	}
	if got := bakeryOutgoingText(env.sender.last()); !strings.Contains(got, "吃掉了") {
		t.Fatalf("eat reply = %q", got)
	}
	afterEat, _ := env.bag(env.user)
	if afterEat.Name != "昵称乙" || afterEat.Eaten < 1 || afterEat.Owned+afterEat.Eaten != x.Owned {
		t.Fatalf("bag after eat = %+v", afterEat)
	}
	if len(env.renderer.snapshot()) != 0 {
		t.Fatal("eat triggered renderer")
	}

	// Long snapshots are capped at 16 runes with an ellipsis.
	env.now = time.Unix(300, 0)
	longName := strings.Repeat("名", 30)
	result, err = env.call("bakery.shop", env.contextFor(env.user, "#买面包", bakeryConfig(true, true), longName, ""))
	if err != nil || result != sdk.Stop {
		t.Fatalf("long-name buy = %v, %v", result, err)
	}
	longBag, _ := env.bag(env.user)
	if runes := []rune(longBag.Name); len(runes) != 16 || runes[15] != '…' {
		t.Fatalf("long snapshot = %q (%d runes)", longBag.Name, len(runes))
	}

	// An event with no sender info leaves the snapshot empty and omits JSON name.
	result, err = env.call("bakery.shop", env.context("#啃面包", bakeryConfig(true, true)))
	if err != nil || result != sdk.Stop {
		t.Fatalf("anonymous eat = %v, %v", result, err)
	}
	anonymous, rawAnonymous := env.bag(env.user)
	if anonymous.Name != "" || bytes.Contains(rawAnonymous, []byte(`"name"`)) {
		t.Fatalf("anonymous snapshot = %q raw=%s", anonymous.Name, rawAnonymous)
	}

	// Legacy bag JSON without the name field still unmarshals and updates.
	legacy := []byte(`{"Owned":2,"Eaten":1,"Next":0}`)
	if err := env.store.Set(context.Background(), bagKey(env.account, env.group, env.user), legacy, bagTTL); err != nil {
		t.Fatal(err)
	}
	result, err = env.call("bakery.shop", env.contextFor(env.user, "#啃面包", bakeryConfig(true, true), "旧档新名", ""))
	if err != nil || result != sdk.Stop {
		t.Fatalf("legacy eat = %v, %v", result, err)
	}
	legacyBag, _ := env.bag(env.user)
	if legacyBag.Owned+legacyBag.Eaten != 3 || legacyBag.Name != "旧档新名" {
		t.Fatalf("legacy bag after eat = %+v", legacyBag)
	}
}

func TestSenderNameSanitize(t *testing.T) {
	if got := sanitizeName(" 阿​甲\t乙 "); got != "阿甲乙" {
		t.Fatalf("sanitize control/tab = %q", got)
	}
	if got := sanitizeName("  多   空  格 "); got != "多 空 格" {
		t.Fatalf("sanitize spaces = %q", got)
	}
	if got := sanitizeName(strings.Repeat("长", 16)); len([]rune(got)) != 16 || got != strings.Repeat("长", 16) {
		t.Fatalf("16 runes = %q", got)
	}
	if got := sanitizeName(strings.Repeat("长", 17)); len([]rune(got)) != 16 || !strings.HasSuffix(got, "…") {
		t.Fatalf("17 runes = %q", got)
	}
	if got := sanitizeName("\x00‮​  "); got != "" {
		t.Fatalf("invisible only = %q", got)
	}
	if got := sanitizeName(string([]byte{0xff, 0xfe})); got != "" {
		t.Fatalf("invalid utf8 = %q", got)
	}
	evt := &sdk.Event{Sender: sdk.SenderInfo{Card: "  ", Nickname: "昵称"}}
	if got := senderName(evt); got != "昵称" {
		t.Fatalf("senderName fallback = %q", got)
	}
	evt = &sdk.Event{Sender: sdk.SenderInfo{Card: "卡片", Nickname: "昵称"}}
	if got := senderName(evt); got != "卡片" {
		t.Fatalf("senderName card = %q", got)
	}
	if got := senderName(nil); got != "" {
		t.Fatalf("senderName(nil) = %q", got)
	}
}

func TestHelpCardGroupPrivateFallbackAndOrigin(t *testing.T) {
	env := newBakeryEnv(t)
	original := bakeryPNG()
	env.bgEnabled = true
	env.bg = BackgroundImage{
		URI:          "data:image/png;base64," + base64.StdEncoding.EncodeToString(original),
		Original:     original,
		OriginalMIME: "image/png",
	}
	result, err := env.shop("#面包帮助", bakeryConfig(true, true))
	if err != nil || result != sdk.Stop {
		t.Fatalf("help = %v, %v", result, err)
	}
	requests := env.renderer.snapshot()
	if len(requests) != 1 {
		t.Fatalf("help render requests = %d", len(requests))
	}
	request := requests[0]
	if request.Options.Width != 760 || request.Options.Height != 468 || request.Options.DeviceScaleFactor != 2 ||
		request.Options.WaitUntil != sdk.WaitDocumentStable || request.Options.WaitSelector != "#ready" ||
		!request.Options.OmitBackground || request.Options.CaptureSelector != ".card" {
		t.Fatalf("help render options = %+v", request.Options)
	}
	if got := strings.Count(request.HTML, `<div class="row">`); got != 4 {
		t.Fatalf("help card rows = %d, want 4", got)
	}
	for _, want := range []string{
		"BREAD SHOP", "面包商店", "#买面包", "#啃面包 / #吃面包", "#面包记录", "#面包排行",
		"#查看原图", "use_picture", "OTONASHI · 音无", "BAKERY · 群里面包店", `class="card has-hero"`, `id="ready"`,
	} {
		if !strings.Contains(request.HTML, want) {
			t.Fatalf("help HTML missing %q", want)
		}
	}
	for _, banned := range []string{`style="`, "<script", "http://", "https://"} {
		if strings.Contains(request.HTML, banned) {
			t.Fatalf("help HTML contains %q", banned)
		}
	}
	reply := env.sender.last()
	if len(reply.Message) != 1 || reply.Message[0].Type != "image" {
		t.Fatalf("help reply = %+v", reply)
	}
	if _, _, err := pluginkit.DecodeCardBytes(reply.Message[0]); err != nil {
		t.Fatal(err)
	}
	if len(env.bgReq) != 1 || env.bgReq[0].AccountID != env.account || env.bgReq[0].GroupID != env.group || env.bgReq[0].UserID != env.user {
		t.Fatalf("help background request = %+v", env.bgReq)
	}
	// Group-scoped quoted origin returns original bytes.
	env.sender.clear()
	result, err = env.call("bakery.origin", env.quoteContext(1, 3002, env.group, "#查看原图"))
	if err != nil || result != sdk.Stop {
		t.Fatalf("group origin = %v, %v", result, err)
	}
	if got := bakeryOutgoingImage(t, env.sender.last()); !bytes.Equal(got, original) {
		t.Fatal("group origin bytes mismatch")
	}

	// Help works in private chat and records a private-scoped receipt.
	env.sender.clear()
	privCtx := env.privateContext(env.user, "#面包商店", bakeryConfig(true, true))
	result, err = env.call("bakery.shop", privCtx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("private help = %v, %v", result, err)
	}
	if len(env.renderer.snapshot()) != 2 {
		t.Fatalf("private help renders = %d", len(env.renderer.snapshot()))
	}
	privateReply := env.sender.last()
	if len(privateReply.Message) != 1 || privateReply.Message[0].Type != "image" {
		t.Fatalf("private help reply = %+v", privateReply)
	}
	if lastReq := env.bgReq[len(env.bgReq)-1]; lastReq.GroupID != 0 || lastReq.UserID != env.user {
		t.Fatalf("private background request = %+v", lastReq)
	}
	env.sender.mu.Lock()
	privateID := env.sender.nextID
	env.sender.mu.Unlock()
	env.sender.clear()
	result, err = env.call("bakery.origin", env.quoteContext(privateID, env.user, 0, "#查看原图"))
	if err != nil || result != sdk.Stop {
		t.Fatalf("private origin = %v, %v", result, err)
	}
	if got := bakeryOutgoingImage(t, env.sender.last()); !bytes.Equal(got, original) {
		t.Fatal("private origin bytes mismatch")
	}
	// Another private user cannot read this receipt.
	env.sender.clear()
	result, err = env.call("bakery.origin", env.quoteContext(privateID, env.user+1, 0, "#查看原图"))
	if err != nil || result != sdk.Stop {
		t.Fatalf("other-user private origin = %v, %v", result, err)
	}
	if img := bakeryOutgoingImage(t, env.sender.last()); img != nil {
		t.Fatal("private origin leaked image to another user")
	}
	if got := bakeryOutgoingText(env.sender.last()); !strings.Contains(got, pluginkit.OriginMissingText) {
		t.Fatalf("other-user private origin text = %q", got)
	}

	// Fallback paths return the original help text without calling the renderer.
	env.sender.clear()
	before := len(env.renderer.snapshot())
	result, err = env.shop("#面包帮助", bakeryConfig(true, false))
	if err != nil || result != sdk.Stop {
		t.Fatalf("help use_picture=false = %v, %v", result, err)
	}
	if got := bakeryOutgoingText(env.sender.last()); got != help {
		t.Fatalf("help fallback = %q", got)
	}
	env.sender.clear()
	ctx := env.context("#面包帮助", bakeryConfig(true, true))
	ctx.Render = nil
	result, err = env.call("bakery.shop", ctx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("help nil renderer = %v, %v", result, err)
	}
	if got := bakeryOutgoingText(env.sender.last()); got != help {
		t.Fatalf("help nil renderer fallback = %q", got)
	}
	if len(env.renderer.snapshot()) != before {
		t.Fatal("fallback help called renderer")
	}
}

func TestRecordCardStatsCooldownAndFallbacks(t *testing.T) {
	env := newBakeryEnv(t)
	env.now = time.Unix(1000, 0)
	env.seedBag(env.user, inventory{Owned: 7, Eaten: 14, Next: 1018, Name: "阿甲"})
	env.seedBoard(board{env.user: 7, 910002: 12, 910003: 3})

	// Active cooldown and rank from board.
	result, err := env.shop("#面包记录", bakeryConfig(true, true))
	if err != nil || result != sdk.Stop {
		t.Fatalf("record = %v, %v", result, err)
	}
	requests := env.renderer.snapshot()
	if len(requests) != 1 {
		t.Fatalf("record renders = %d", len(requests))
	}
	request := requests[0]
	if request.Options.Width != 760 || request.Options.Height != 408 || request.Options.DeviceScaleFactor != 2 || request.Options.CaptureSelector != ".card" {
		t.Fatalf("record options = %+v", request.Options)
	}
	for _, want := range []string{
		"BREAD LOG", "我的面包", "当前持有", "7 个", "累计吃掉", "14 个", "本群排名",
		"第 2 / 3", "下次购买：18 秒后", "面包还在烤", "发送 #买面包", "OTONASHI · 音无",
	} {
		if !strings.Contains(request.HTML, want) {
			t.Fatalf("record HTML missing %q", want)
		}
	}
	if len(env.sender.last().Message) != 1 || env.sender.last().Message[0].Type != "image" {
		t.Fatalf("record reply = %+v", env.sender.last())
	}

	// After cooldown the status shows ready immediately.
	env.now = time.Unix(1020, 0)
	result, err = env.shop("#面包记录", bakeryConfig(true, true))
	if err != nil || result != sdk.Stop {
		t.Fatalf("record ready = %v, %v", result, err)
	}
	if html := env.renderer.snapshot()[1].HTML; !strings.Contains(html, "下次购买：现在可以购买") {
		t.Fatalf("ready HTML missing immediate cooldown: %s", html)
	}

	// Missing bag and missing board entry show zeros/unranked.
	env.user = 910099
	env.sender.clear()
	result, err = env.shop("#面包记录", bakeryConfig(true, true))
	if err != nil || result != sdk.Stop {
		t.Fatalf("empty record = %v, %v", result, err)
	}
	emptyHTML := env.renderer.snapshot()[2].HTML
	if !strings.Contains(emptyHTML, "未上榜") || !strings.Contains(emptyHTML, "0 个") || !strings.Contains(emptyHTML, "现在可以购买") {
		t.Fatalf("empty record HTML = %s", emptyHTML)
	}

	// use_picture false and nil renderer fall back to the exact text message.
	env.sender.clear()
	before := len(env.renderer.snapshot())
	result, err = env.shop("#面包记录", bakeryConfig(true, false))
	if err != nil || result != sdk.Stop {
		t.Fatalf("record fallback = %v, %v", result, err)
	}
	if got := bakeryOutgoingText(env.sender.last()); got != "【我的面包】还剩 0 个，累计吃掉 0 个。" {
		t.Fatalf("record fallback text = %q", got)
	}
	if len(env.renderer.snapshot()) != before {
		t.Fatal("record fallback rendered")
	}

	// Private chat rejects record with the shop guidance.
	env.sender.clear()
	result, err = env.call("bakery.shop", env.privateContext(env.user, "#面包记录", bakeryConfig(true, true)))
	if err != nil || result != sdk.Stop {
		t.Fatalf("private record = %v, %v", result, err)
	}
	if got := bakeryOutgoingText(env.sender.last()); !strings.Contains(got, "面包商店在群里营业") {
		t.Fatalf("private record text = %q", got)
	}

	// Corrupt bag and corrupt board produce the read-error text.
	env.user = 3001
	if err := env.store.Set(context.Background(), bagKey(env.account, env.group, env.user), []byte("{bad"), bagTTL); err != nil {
		t.Fatal(err)
	}
	result, err = env.shop("#面包记录", bakeryConfig(true, true))
	if err != nil || result != sdk.Stop {
		t.Fatalf("corrupt bag record = %v, %v", result, err)
	}
	if got := bakeryOutgoingText(env.sender.last()); got != "面包记录暂时读不到，请稍后再试。" {
		t.Fatalf("corrupt bag text = %q", got)
	}
	env2 := newBakeryEnv(t)
	env2.seedBag(env2.user, inventory{Owned: 1})
	if err := env2.store.Set(context.Background(), boardKey(env2.account, env2.group), []byte("{bad"), boardTTL); err != nil {
		t.Fatal(err)
	}
	result, err = env2.shop("#面包记录", bakeryConfig(true, true))
	if err != nil || result != sdk.Stop {
		t.Fatalf("corrupt board record = %v, %v", result, err)
	}
	if got := bakeryOutgoingText(env2.sender.last()); got != "面包记录暂时读不到，请稍后再试。" {
		t.Fatalf("corrupt board record text = %q", got)
	}
}

func TestBoardCardSelectionNamesFallbacksAndOrigin(t *testing.T) {
	env := newBakeryEnv(t)
	original := bakeryPNG()
	env.bgEnabled = true
	env.bg = BackgroundImage{
		URI:          "data:image/png;base64," + base64.StdEncoding.EncodeToString(original),
		Original:     original,
		OriginalMIME: "image/png",
	}
	b := board{
		910001: 30, 910002: 25, 910003: 20, 910004: 15, 910005: 15,
		910006: 12, 910007: 10, 910008: 9, 910009: 8, 910010: 7,
		910011: 5, 910012: 4,
	}
	env.seedBoard(b)
	names := map[int64]string{
		910001: "阿甲", 910002: "阿乙", 910004: `<script>alert(1)</script>`,
		910005: "小戊", 910006: "小己", 910007: "小庚", 910008: "小辛",
		910009: "小壬", 910010: "小癸", 910011: "隐藏十一", 910012: "阿尾",
	}
	for id, name := range names {
		env.seedBag(id, inventory{Owned: b[id], Name: name})
	}
	// 910003 is an old record without a name snapshot.
	env.seedBag(910003, inventory{Owned: 20})

	env.store.resetGets()
	env.sender.clear()
	user := int64(910012) // rank 12, outside top 10
	result, err := env.call("bakery.shop", env.contextFor(user, "#面包排行", bakeryConfig(true, true), "", ""))
	if err != nil || result != sdk.Stop {
		t.Fatalf("board = %v, %v", result, err)
	}
	requests := env.renderer.snapshot()
	if len(requests) != 1 {
		t.Fatalf("board renders = %d", len(requests))
	}
	request := requests[0]
	if request.Options.Width != 760 || request.Options.Height != 902 || request.Options.DeviceScaleFactor != 2 || request.Options.CaptureSelector != ".card" {
		t.Fatalf("board options = %+v", request.Options)
	}
	if got := strings.Count(request.HTML, `<div class="row">`) + strings.Count(request.HTML, `<div class="row self">`); got != 11 {
		t.Fatalf("board rows = %d, want 11 (top 10 + self)", got)
	}
	if got := strings.Count(request.HTML, `<div class="row self">`); got != 1 {
		t.Fatalf("board self rows = %d, want 1", got)
	}
	for _, want := range []string{
		"BREAD BOARD", "本群面包排行", "共 12 位参与者 · 展示前 10 名 · 含你的名次",
		"阿甲", "小戊", "群友 #3", "阿尾", "这是你", "&lt;script&gt;", "OTONASHI · 音无",
	} {
		if !strings.Contains(request.HTML, want) {
			t.Fatalf("board HTML missing %q", want)
		}
	}
	if strings.Contains(request.HTML, "<script>") || strings.Contains(request.HTML, "隐藏十一") {
		t.Fatal("board HTML leaked script or undisplayed member")
	}
	for _, id := range []string{"910011", "910012", "910001"} {
		if strings.Contains(request.HTML, id) {
			t.Fatalf("board HTML leaked full user id %s", id)
		}
	}
	// Only the displayed top-10 plus self bags were read exactly once.
	for id := range b {
		key := bagKey(env.account, env.group, id)
		wantCount := 1
		if id == 910011 {
			wantCount = 0
		}
		if got := env.store.getCount(key); got != wantCount {
			t.Fatalf("bag read count for %d = %d, want %d", id, got, wantCount)
		}
	}
	// Origin receipt for the board card.
	env.sender.clear()
	result, err = env.call("bakery.origin", env.quoteContext(1, user, env.group, "#查看原图"))
	if err != nil || result != sdk.Stop {
		t.Fatalf("board origin = %v, %v", result, err)
	}
	if got := bakeryOutgoingImage(t, env.sender.last()); !bytes.Equal(got, original) {
		t.Fatal("board origin bytes mismatch")
	}

	// A user inside the top 10 is highlighted once and not duplicated.
	env.sender.clear()
	env.store.resetGets()
	userInTop := int64(910004)
	result, err = env.call("bakery.shop", env.contextFor(userInTop, "#面包排行", bakeryConfig(true, true), "", ""))
	if err != nil || result != sdk.Stop {
		t.Fatalf("in-top board = %v, %v", result, err)
	}
	second := env.renderer.snapshot()[1]
	if second.Options.Height != 840 {
		t.Fatalf("in-top board height = %d, want 840", second.Options.Height)
	}
	if got := strings.Count(second.HTML, `<div class="row">`) + strings.Count(second.HTML, `<div class="row self">`); got != 10 {
		t.Fatalf("in-top rows = %d, want 10", got)
	}
	if got := strings.Count(second.HTML, `<div class="row self">`); got != 1 {
		t.Fatalf("in-top self rows = %d, want 1", got)
	}
	if strings.Count(second.HTML, "这是你") != 1 {
		t.Fatalf("in-top self detail count = %d", strings.Count(second.HTML, "这是你"))
	}
	if env.store.getCount(bagKey(env.account, env.group, 910011)) != 0 {
		t.Fatal("in-top board read an undisplayed bag")
	}

	// Tie order follows user ID ascending (910004 before 910005).
	rank4 := strings.Index(second.HTML, "&lt;script&gt;")
	rank5 := strings.Index(second.HTML, "小戊")
	if rank4 < 0 || rank5 < 0 || rank4 > rank5 {
		t.Fatal("tie ordering on board is not userID ascending")
	}

	// Fallback to b.ranking(user) when use_picture is off.
	env.sender.clear()
	before := len(env.renderer.snapshot())
	result, err = env.call("bakery.shop", env.contextFor(user, "#面包排行", bakeryConfig(true, false), "", ""))
	if err != nil || result != sdk.Stop {
		t.Fatalf("board fallback = %v, %v", result, err)
	}
	if got := bakeryOutgoingText(env.sender.last()); got != b.ranking(user) {
		t.Fatalf("board fallback text = %q, want %q", got, b.ranking(user))
	}
	if !strings.Contains(b.ranking(user), "你排第 12 名 · 4 个") {
		t.Fatalf("ranking fallback = %q", b.ranking(user))
	}
	if len(env.renderer.snapshot()) != before {
		t.Fatal("board fallback rendered")
	}

	// Empty board renders the empty card with 340 px height and exact fallback.
	emptyEnv := newBakeryEnv(t)
	emptyEnv.sender.clear()
	result, err = emptyEnv.shop("#面包排行", bakeryConfig(true, true))
	if err != nil || result != sdk.Stop {
		t.Fatalf("empty board = %v, %v", result, err)
	}
	emptyReq := emptyEnv.renderer.snapshot()[0]
	if emptyReq.Options.Height != 340 {
		t.Fatalf("empty board height = %d, want 340", emptyReq.Options.Height)
	}
	for _, want := range []string{`class="empty"`, "本群还没有面包", "#买面包"} {
		if !strings.Contains(emptyReq.HTML, want) {
			t.Fatalf("empty board HTML missing %q", want)
		}
	}
	emptyEnv.sender.clear()
	result, err = emptyEnv.shop("#面包排行", bakeryConfig(true, false))
	if err != nil || result != sdk.Stop {
		t.Fatalf("empty board fallback = %v, %v", result, err)
	}
	if got := bakeryOutgoingText(emptyEnv.sender.last()); got != "本群还没有面包，发送 #买面包 领一份吧。" {
		t.Fatalf("empty board fallback text = %q", got)
	}

	// User outside a small board has no self row.
	small := newBakeryEnv(t)
	small.seedBoard(board{910001: 3, 910002: 2, 910003: 1})
	small.seedBag(910001, inventory{Owned: 3, Name: "甲"})
	result, err = small.call("bakery.shop", small.contextFor(910099, "#面包排行", bakeryConfig(true, true), "", ""))
	if err != nil || result != sdk.Stop {
		t.Fatalf("small board = %v, %v", result, err)
	}
	smallReq := small.renderer.snapshot()[0]
	smallRows := strings.Count(smallReq.HTML, `<div class="row">`) + strings.Count(smallReq.HTML, `<div class="row self">`)
	if smallReq.Options.Height != 406 || smallRows != 3 || strings.Contains(smallReq.HTML, "这是你") {
		t.Fatalf("small board rows/height mismatch height=%d html=%s", smallReq.Options.Height, smallReq.HTML)
	}

	// Corrupt board and private chat keep their plain-text behaviors.
	corrupt := newBakeryEnv(t)
	if err := corrupt.store.Set(context.Background(), boardKey(corrupt.account, corrupt.group), []byte("{bad"), boardTTL); err != nil {
		t.Fatal(err)
	}
	result, err = corrupt.shop("#面包排行", bakeryConfig(true, true))
	if err != nil || result != sdk.Stop {
		t.Fatalf("corrupt board = %v, %v", result, err)
	}
	if got := bakeryOutgoingText(corrupt.sender.last()); got != "面包记录暂时读不到，请稍后再试。" {
		t.Fatalf("corrupt board text = %q", got)
	}
	if len(corrupt.renderer.snapshot()) != 0 {
		t.Fatal("corrupt board rendered")
	}
	privateEnv := newBakeryEnv(t)
	result, err = privateEnv.call("bakery.shop", privateEnv.privateContext(privateEnv.user, "#面包排行", bakeryConfig(true, true)))
	if err != nil || result != sdk.Stop {
		t.Fatalf("private board = %v, %v", result, err)
	}
	if got := bakeryOutgoingText(privateEnv.sender.last()); !strings.Contains(got, "面包商店在群里营业") {
		t.Fatalf("private board text = %q", got)
	}
	if len(privateEnv.renderer.snapshot()) != 0 {
		t.Fatal("private board rendered")
	}
}

func TestCardHeightsFallbacksCompressionAndEscaping(t *testing.T) {
	if cardFixedHeight() != 226 {
		t.Fatalf("cardFixedHeight = %d, want 226", cardFixedHeight())
	}
	if helpCardHeight() != 468 || recordCardHeight() != 408 || boardCardHeight(0) != 340 || boardCardHeight(1) != 282 || boardCardHeight(10) != 840 || boardCardHeight(11) != 902 {
		t.Fatalf("height model mismatch: help=%d record=%d board0=%d board1=%d board10=%d board11=%d",
			helpCardHeight(), recordCardHeight(), boardCardHeight(0), boardCardHeight(1), boardCardHeight(10), boardCardHeight(11))
	}

	t.Run("render_error_empty_compress_template", func(t *testing.T) {
		cases := []struct {
			name string
			set  func(env *bakeryEnv)
		}{
			{"render_error", func(env *bakeryEnv) {
				env.renderer.outcome = func(sdk.RenderRequest) sdk.RenderOutcome {
					return sdk.RenderOutcome{Text: "offline", Err: errors.New("offline")}
				}
			}},
			{"empty_image", func(env *bakeryEnv) {
				env.renderer.outcome = func(sdk.RenderRequest) sdk.RenderOutcome {
					return sdk.RenderOutcome{Image: &sdk.RenderImage{}}
				}
			}},
			{"compress_failure", func(env *bakeryEnv) {
				garbage := append([]byte("not-a-png"), bytes.Repeat([]byte{0xAB}, pluginkit.MaxCardBytes+16)...)
				env.renderer.outcome = func(sdk.RenderRequest) sdk.RenderOutcome {
					return sdk.RenderOutcome{Image: &sdk.RenderImage{Data: garbage}}
				}
			}},
			{"template_error", func(env *bakeryEnv) {
				saved := bakeryTemplates["help"]
				bakeryTemplates["help"] = nil
				env.t.Cleanup(func() { bakeryTemplates["help"] = saved })
			}},
		}
		for _, testCase := range cases {
			env := newBakeryEnv(t)
			testCase.set(env)
			result, err := env.shop("#面包帮助", bakeryConfig(true, true))
			if err != nil || result != sdk.Stop {
				t.Fatalf("%s: result = %v, %v", testCase.name, result, err)
			}
			if got := bakeryOutgoingText(env.sender.last()); got != help {
				t.Fatalf("%s: fallback = %q", testCase.name, got)
			}
			if len(env.sender.last().Message) != 1 || env.sender.last().Message[0].Type != "text" {
				t.Fatalf("%s: fallback is not plain text", testCase.name)
			}
		}
	})

	t.Run("large_png_compresses_to_jpeg", func(t *testing.T) {
		env := newBakeryEnv(t)
		large := bakeryNoisyPNG(320, 320)
		if len(large) <= pluginkit.MaxCardBytes {
			t.Fatalf("fixture PNG = %d, want > %d", len(large), pluginkit.MaxCardBytes)
		}
		env.renderer.data = large
		result, err := env.shop("#面包帮助", bakeryConfig(true, true))
		if err != nil || result != sdk.Stop {
			t.Fatalf("result = %v, %v", result, err)
		}
		segment := bakeryImageSegment(t, env.sender.last())
		decoded, format, err := pluginkit.DecodeCardBytes(segment)
		if err != nil {
			t.Fatal(err)
		}
		if format != "jpeg" || len(decoded) > pluginkit.MaxCardBytes {
			t.Fatalf("compressed format=%s size=%d", format, len(decoded))
		}
	})

	t.Run("invalid_background_dropped", func(t *testing.T) {
		env := newBakeryEnv(t)
		env.bgEnabled = true
		env.bg = BackgroundImage{
			URI:          `data:image/png;base64,AAAA");}body{`,
			Original:     bakeryPNG(),
			OriginalMIME: "image/png",
		}
		result, err := env.shop("#面包帮助", bakeryConfig(true, true))
		if err != nil || result != sdk.Stop {
			t.Fatalf("result = %v, %v", result, err)
		}
		html := env.renderer.snapshot()[0].HTML
		if strings.Contains(html, `class="card has-hero"`) || strings.Contains(html, "AAAA\"") {
			t.Fatal("invalid background leaked into card")
		}
		sum := sha256.Sum256(bakeryPNG())
		if _, err := env.store.KVStore.Get(context.Background(), pluginkit.OriginImageKey(hex.EncodeToString(sum[:]))); err == nil {
			t.Fatal("invalid background stored original bytes")
		}
	})

	t.Run("html_escape_and_background_injection", func(t *testing.T) {
		if bakeryTemplateErr != nil {
			t.Fatal(bakeryTemplateErr)
		}
		malicious := `<script>alert(1)</script>`
		view := buildBoardCardView(board{1: 5, 2: 3}, 1, map[int64]string{1: malicious, 2: `"><img src=x onerror=alert(1)>`})
		chrome := view.chrome()
		chrome.Style = template.CSS(bakeryStyle)
		chrome.BackgroundURI = `data:image/png;base64,AAAA");}body{background:url(http://evil)`
		page, err := bakeryTemplates["board"].Render(view)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(page, "<script>") || strings.Contains(page, "<img") {
			t.Fatal("unescaped HTML leaked")
		}
		if !strings.Contains(page, "&lt;script&gt;") || !strings.Contains(page, "&lt;img src=x") {
			t.Fatal("escaped HTML text missing")
		}
		if strings.Contains(page, `style="`) {
			t.Fatal("inline style attribute present")
		}
		for _, banned := range []string{"http://", "https://", "evil", "background-image: url(", `class="card has-hero"`} {
			if strings.Contains(page, banned) {
				t.Fatalf("malicious background leaked %q", banned)
			}
		}
		valid := buildBoardCardView(board{1: 5}, 1, map[int64]string{1: "甲"})
		validChrome := valid.chrome()
		validChrome.Style = template.CSS(bakeryStyle)
		validChrome.BackgroundURI = "data:image/png;base64,AAAA"
		page, err = bakeryTemplates["board"].Render(valid)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(page, `class="card has-hero"`) || !strings.Contains(page, `background-image: url("data:image/png;base64,AAAA")`) {
			t.Fatal("valid hero data URI missing")
		}
	})
}

func TestBoardRankingLegacyFallback(t *testing.T) {
	// Ensure the legacy text formatter stays deterministic for the fallback path.
	b := board{1: 5, 2: 5, 3: 1}
	if got := b.ranking(3); !strings.Contains(got, "第 3 名 · 1 个（你）") {
		t.Fatalf("ranking = %q", got)
	}
	if got := boardSelection(b, 2); len(got) != 3 || got[0].ID != 1 || got[1].ID != 2 || !got[1].Self {
		t.Fatalf("board selection = %+v", got)
	}
	view := buildBoardCardView(b, 2, map[int64]string{1: "甲", 2: "乙"})
	if view.Height != boardCardHeight(3) || len(view.Rows) != 3 || !view.Rows[1].Self || view.Rows[1].Rank != 2 || view.Rows[1].Name != "乙" {
		t.Fatalf("board view = %+v", view)
	}
}
