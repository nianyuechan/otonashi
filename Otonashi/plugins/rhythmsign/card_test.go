package rhythmsign

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type mapConfigView map[string]json.RawMessage

func (mapConfigView) Revision() uint64 { return 1 }
func (v mapConfigView) Get(key string) (json.RawMessage, bool) {
	raw, ok := v[key]
	if !ok {
		return nil, false
	}
	return append(json.RawMessage(nil), raw...), true
}

func testConfig(enabled, usePicture bool) sdk.ConfigView {
	enabledRaw, _ := json.Marshal(enabled)
	pictureRaw, _ := json.Marshal(usePicture)
	return mapConfigView{"enabled": enabledRaw, "use_picture": pictureRaw}
}

type cardSender struct {
	mu       sync.Mutex
	messages []sdk.Outgoing
	nextID   int64
	fail     error
}

func (s *cardSender) SendMessage(_ context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return sdk.SendResult{}, s.fail
	}
	s.nextID++
	s.messages = append(s.messages, outgoing)
	return sdk.SendResult{MessageID: s.nextID}, nil
}

func (*cardSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *cardSender) snapshot() []sdk.Outgoing {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sdk.Outgoing(nil), s.messages...)
}

func (s *cardSender) last() sdk.Outgoing {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.messages) == 0 {
		return sdk.Outgoing{}
	}
	return s.messages[len(s.messages)-1]
}

type cardRenderer struct {
	mu       sync.Mutex
	requests []sdk.RenderRequest
	outcome  func(sdk.RenderRequest) sdk.RenderOutcome
	data     []byte
}

func (r *cardRenderer) Render(_ context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	r.RenderWithFallback(context.Background(), request)
	return sdk.RenderImage{Data: testPNG(), Width: request.Options.Width, Height: request.Options.Height, Format: "png"}, nil
}

func (r *cardRenderer) RenderWithFallback(_ context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	r.mu.Lock()
	r.requests = append(r.requests, request)
	outcome := r.outcome
	data := r.data
	r.mu.Unlock()
	if outcome != nil {
		return outcome(request)
	}
	if len(data) == 0 {
		data = testPNG()
	}
	return sdk.RenderOutcome{Image: &sdk.RenderImage{Data: append([]byte(nil), data...), Width: request.Options.Width, Height: request.Options.Height, Format: "png"}}
}

func (r *cardRenderer) snapshot() []sdk.RenderRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]sdk.RenderRequest(nil), r.requests...)
}

func testPNG() []byte {
	picture := image.NewRGBA(image.Rect(0, 0, 4, 4))
	picture.Set(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	var buffer bytes.Buffer
	_ = png.Encode(&buffer, picture)
	return buffer.Bytes()
}

func noisyPNG(width, height int) []byte {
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

type multiRuleRouter struct {
	rules    []sdk.Rule
	handlers map[string]sdk.HandlerFunc
}

func newMultiRuleRouter() *multiRuleRouter {
	return &multiRuleRouter{handlers: map[string]sdk.HandlerFunc{}}
}

func (r *multiRuleRouter) Rule(rule sdk.Rule, handler sdk.HandlerFunc) error {
	r.rules = append(r.rules, rule)
	r.handlers[rule.ID] = handler
	return nil
}

func (*multiRuleRouter) Accept(sdk.AcceptFunc) error       { return nil }
func (*multiRuleRouter) Task(sdk.Task, sdk.TaskFunc) error { return nil }

type highArbiter struct{}

func (highArbiter) ClaimsText(string) bool           { return true }
func (highArbiter) ClaimsLiteral(string) bool        { return true }
func (highArbiter) ClaimsHigherPriority(string) bool { return true }

type testEnv struct {
	t         *testing.T
	now       time.Time
	account   int64
	user      int64
	group     int64
	store     sdk.KVStore
	sender    *cardSender
	renderer  *cardRenderer
	router    *multiRuleRouter
	p         plugin
	bgReq     []BackgroundImageRequest
	bg        BackgroundImage
	bgEnabled bool
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	loc := time.FixedZone("CST", 8*3600)
	env := &testEnv{
		t:        t,
		now:      time.Date(2026, 12, 15, 10, 0, 0, 0, loc),
		account:  9001,
		user:     3001,
		group:    7001,
		store:    storage.NewMemory().Scope(PluginID),
		sender:   &cardSender{},
		renderer: &cardRenderer{},
		router:   newMultiRuleRouter(),
	}
	opts := Options{
		Now:      func() time.Time { return env.now },
		Location: loc,
		BackgroundImageWithOrigin: func(_ context.Context, request BackgroundImageRequest) BackgroundImage {
			env.bgReq = append(env.bgReq, request)
			if env.bgEnabled {
				return env.bg
			}
			return BackgroundImage{}
		},
	}
	env.p = NewWithOptions(opts).(plugin)
	if err := env.p.Register(env.router); err != nil {
		t.Fatalf("Register: %v", err)
	}
	return env
}

func (e *testEnv) context(text string, cfg sdk.ConfigView) *sdk.Context {
	event := &sdk.Event{
		SelfID: e.account, MessageType: "group", GroupID: e.group, UserID: e.user,
		Message: []sdk.Segment{sdk.Text(text)},
	}
	return &sdk.Context{
		Event:   event,
		Sender:  e.sender,
		Store:   e.store,
		Render:  e.renderer,
		Config:  cfg,
		Runtime: sdk.RuntimeContext{AccountID: e.account, GroupID: e.group, UserID: e.user, MessageType: "group"},
	}
}

func (e *testEnv) quoteContext(messageID, user int64, text string) *sdk.Context {
	event := &sdk.Event{
		SelfID: e.account, MessageType: "group", GroupID: e.group, UserID: user,
		Message: []sdk.Segment{sdk.Reply(messageID), sdk.Text(text)},
	}
	return &sdk.Context{
		Event:   event,
		Sender:  e.sender,
		Store:   e.store,
		Render:  e.renderer,
		Config:  testConfig(true, true),
		Runtime: sdk.RuntimeContext{AccountID: e.account, GroupID: e.group, UserID: user, MessageType: "group"},
	}
}

func (e *testEnv) call(id string, ctx *sdk.Context) (sdk.Result, error) {
	handler := e.router.handlers[id]
	if handler == nil {
		e.t.Fatalf("missing handler %s", id)
	}
	return handler(context.Background(), ctx)
}

func (e *testEnv) renderSign() (sdk.Result, error) {
	return e.call("rhythmsign.daily", e.context("#pgr今日人品", testConfig(true, true)))
}

func TestDescriptorConfigSchemaAndOptionsDefaults(t *testing.T) {
	p := New()
	descriptor := p.Descriptor()
	if descriptor.ID != "rhythmsign" || descriptor.Priority != 45 {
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
		t.Fatalf("schema.Validate: %v", err)
	}
	if len(schema.Fields) != 2 || schema.Fields[0].Key != "enabled" || schema.Fields[0].Title != "启用" ||
		schema.Fields[1].Key != "use_picture" || schema.Fields[1].Title != "图片卡片" ||
		schema.Fields[0].Kind != sdk.ConfigFieldBool || schema.Fields[1].Kind != sdk.ConfigFieldBool ||
		schema.Fields[0].Default != true || schema.Fields[1].Default != true {
		t.Fatalf("schema fields = %+v", schema.Fields)
	}
	pl := NewWithOptions(Options{}).(plugin)
	if pl.now == nil || pl.loc == nil || pl.backgroundOrigin != nil {
		t.Fatalf("zero options plugin = %+v", pl)
	}
}

func TestRegisterRulesAndOriginArbitration(t *testing.T) {
	env := newTestEnv(t)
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
	if ids["rhythmsign.daily"] != pattern || ids["rhythmsign.origin"] != pluginkit.OriginPattern {
		t.Fatalf("rule patterns = %+v", ids)
	}

	// Daily handler yields to a higher priority claim.
	ctx := env.context("#pgr今日人品", testConfig(true, true))
	ctx.Commands = highArbiter{}
	result, err := env.call("rhythmsign.daily", ctx)
	if err != nil || result != sdk.Next {
		t.Fatalf("higher-priority daily = %v, %v; want Next", result, err)
	}
	if len(env.renderer.snapshot()) != 0 || len(env.sender.snapshot()) != 0 {
		t.Fatal("yielded daily command rendered or replied")
	}

	// Origin handler does not consult ClaimsHigherPriority; explicit command
	// without a quote still answers with guidance when enabled + background set.
	env.bgEnabled = true
	originCtx := env.context("#查看原图", testConfig(true, true))
	originCtx.Commands = highArbiter{}
	result, err = env.call("rhythmsign.origin", originCtx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("origin = %v, %v; want Stop", result, err)
	}
	last := env.sender.last()
	if len(last.Message) == 0 {
		t.Fatal("origin produced no message")
	}
	text, _ := last.Message[len(last.Message)-1].Data["text"].(string)
	if text != pluginkit.OriginNoReplyText {
		t.Fatalf("origin guidance = %q", text)
	}

	// A zero-dependency New() has no background provider, so origin stays Next.
	plain := New().(plugin)
	plainRouter := newMultiRuleRouter()
	if err := plain.Register(plainRouter); err != nil {
		t.Fatal(err)
	}
	plainSender := &cardSender{}
	plainCtx := &sdk.Context{
		Event:   &sdk.Event{SelfID: 9001, GroupID: 7001, UserID: 3001, Message: []sdk.Segment{sdk.Text("#查看原图")}},
		Sender:  plainSender,
		Runtime: sdk.RuntimeContext{AccountID: 9001, GroupID: 7001},
		Config:  testConfig(true, true),
	}
	result, err = plainRouter.handlers["rhythmsign.origin"](context.Background(), plainCtx)
	if err != nil || result != sdk.Next || len(plainSender.snapshot()) != 0 {
		t.Fatalf("origin without provider = %v, %v msgs=%d", result, err, len(plainSender.snapshot()))
	}
}

func TestDailyCardRenderOriginAndQuotedLookup(t *testing.T) {
	env := newTestEnv(t)
	original := testPNG()
	env.bgEnabled = true
	env.bg = BackgroundImage{
		URI:          "data:image/png;base64," + base64.StdEncoding.EncodeToString(original),
		Original:     original,
		OriginalMIME: "image/png",
	}
	data := buildSignData(env.now, env.account, env.user)
	result, err := env.renderSign()
	if err != nil || result != sdk.Stop {
		t.Fatalf("daily render = %v, %v", result, err)
	}
	requests := env.renderer.snapshot()
	if len(requests) != 1 {
		t.Fatalf("render requests = %d", len(requests))
	}
	request := requests[0]
	if request.Options.Width != 760 || request.Options.Height != 520 || request.Options.DeviceScaleFactor != 2 ||
		request.Options.WaitUntil != sdk.WaitDocumentStable || request.Options.WaitSelector != "#ready" ||
		!request.Options.OmitBackground || request.Options.CaptureSelector != ".card" {
		t.Fatalf("render options = %+v", request.Options)
	}
	for _, want := range []string{
		"RHYTHM FORTUNE", "节奏练习签", env.now.Format("2006-01-02"),
		data.Grade, data.Good, data.Avoid, signNote,
		"class=\"meter lv", "OTONASHI · 音无", "RHYTHMSIGN · 每日节奏签",
		`class="card has-hero"`, `id="ready"`,
	} {
		if !bytes.Contains([]byte(request.HTML), []byte(want)) {
			t.Fatalf("card HTML missing %q", want)
		}
	}
	for _, banned := range []string{`style="`, "<script", "http://", "https://", "url(file:"} {
		if bytes.Contains([]byte(request.HTML), []byte(banned)) {
			t.Fatalf("card HTML contains %q", banned)
		}
	}
	if len(env.bgReq) != 1 || env.bgReq[0].AccountID != env.account || env.bgReq[0].GroupID != env.group || env.bgReq[0].UserID != env.user || env.bgReq[0].Store == nil {
		t.Fatalf("background request = %+v", env.bgReq)
	}
	last := env.sender.last()
	if len(last.Message) != 1 || last.Message[0].Type != "image" {
		t.Fatalf("reply = %+v", last)
	}
	decoded, format, err := pluginkit.DecodeCardBytes(last.Message[0])
	if err != nil || format != "png" || !bytes.Equal(decoded, testPNG()) {
		t.Fatalf("decoded reply format=%s err=%v", format, err)
	}
	// Origin receipt stored under the plugin's scoped store.
	sum := sha256.Sum256(original)
	if _, err := env.store.Get(context.Background(), pluginkit.OriginMessageKey(env.account, 1)); err != nil {
		t.Fatalf("origin message receipt missing: %v", err)
	}
	if _, err := env.store.Get(context.Background(), pluginkit.OriginImageKey(hex.EncodeToString(sum[:]))); err != nil {
		t.Fatalf("origin image missing: %v", err)
	}

	// Quoted #查看原图 from another group member returns the original bytes.
	env.sender.messages = nil
	quoteCtx := env.quoteContext(1, 3002, "#查看原图")
	result, err = env.call("rhythmsign.origin", quoteCtx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("quoted origin = %v, %v", result, err)
	}
	originSent := env.sender.last()
	var originImage sdk.Segment
	for _, segment := range originSent.Message {
		if segment.Type == "image" {
			originImage = segment
		}
	}
	back, _, err := pluginkit.DecodeCardBytes(originImage)
	if err != nil || !bytes.Equal(back, original) {
		t.Fatalf("origin image mismatch err=%v", err)
	}

	// A bare 查看原图 quote without a receipt stays silent (Next).
	env.sender.messages = nil
	bareCtx := env.quoteContext(999, 3002, "查看原图")
	result, err = env.call("rhythmsign.origin", bareCtx)
	if err != nil || result != sdk.Next || len(env.sender.snapshot()) != 0 {
		t.Fatalf("bare unreceipted origin = %v, %v msgs=%d", result, err, len(env.sender.snapshot()))
	}

	// Another group quoting the card does not see the receipt: explicit command
	// answers with the missing-receipt text instead of leaking an image.
	env.sender.messages = nil
	cross := env.quoteContext(1, 3002, "#查看原图")
	cross.Event.GroupID = env.group + 1
	cross.Runtime.GroupID = env.group + 1
	result, err = env.call("rhythmsign.origin", cross)
	if err != nil || result != sdk.Stop {
		t.Fatalf("cross-group origin = %v, %v", result, err)
	}
	crossLast := env.sender.last()
	for _, segment := range crossLast.Message {
		if segment.Type == "image" {
			t.Fatal("cross-group origin leaked an image")
		}
	}
	if got, _ := crossLast.Message[len(crossLast.Message)-1].Data["text"].(string); got != pluginkit.OriginMissingText {
		t.Fatalf("cross-group origin text = %q", got)
	}
}

func TestCardFallbackMatrixAndCompression(t *testing.T) {
	t.Run("use_picture_false", func(t *testing.T) {
		env := newTestEnv(t)
		ctx := env.context("#pgr今日人品", testConfig(true, false))
		result, err := env.call("rhythmsign.daily", ctx)
		if err != nil || result != sdk.Stop {
			t.Fatalf("result = %v, %v", result, err)
		}
		if len(env.renderer.snapshot()) != 0 {
			t.Fatal("renderer called when use_picture=false")
		}
		text, _ := env.sender.last().Message[0].Data["text"].(string)
		if text != daily(env.now, env.account, env.user) {
			t.Fatalf("fallback = %q", text)
		}
	})

	t.Run("nil_renderer", func(t *testing.T) {
		env := newTestEnv(t)
		ctx := env.context("#pgr今日人品", testConfig(true, true))
		ctx.Render = nil
		result, err := env.call("rhythmsign.daily", ctx)
		if err != nil || result != sdk.Stop {
			t.Fatalf("result = %v, %v", result, err)
		}
		text, _ := env.sender.last().Message[0].Data["text"].(string)
		if text != daily(env.now, env.account, env.user) {
			t.Fatalf("nil renderer fallback = %q", text)
		}
	})

	t.Run("render_error", func(t *testing.T) {
		env := newTestEnv(t)
		env.renderer.outcome = func(sdk.RenderRequest) sdk.RenderOutcome {
			return sdk.RenderOutcome{Text: "offline", Err: errors.New("renderer offline")}
		}
		result, err := env.renderSign()
		if err != nil || result != sdk.Stop {
			t.Fatalf("result = %v, %v", result, err)
		}
		if got := env.sender.last().Message[0].Data["text"]; got != daily(env.now, env.account, env.user) {
			t.Fatalf("render error fallback = %q", got)
		}
	})

	t.Run("empty_image", func(t *testing.T) {
		env := newTestEnv(t)
		env.renderer.outcome = func(sdk.RenderRequest) sdk.RenderOutcome {
			return sdk.RenderOutcome{Image: &sdk.RenderImage{}}
		}
		result, err := env.renderSign()
		if err != nil || result != sdk.Stop {
			t.Fatalf("result = %v, %v", result, err)
		}
		if got := env.sender.last().Message[0].Data["text"]; got != daily(env.now, env.account, env.user) {
			t.Fatalf("empty image fallback = %q", got)
		}
	})

	t.Run("compress_failure", func(t *testing.T) {
		env := newTestEnv(t)
		garbage := append([]byte("not-a-png"), bytes.Repeat([]byte{0xAB}, pluginkit.MaxCardBytes+16)...)
		env.renderer.outcome = func(sdk.RenderRequest) sdk.RenderOutcome {
			return sdk.RenderOutcome{Image: &sdk.RenderImage{Data: garbage}}
		}
		result, err := env.renderSign()
		if err != nil || result != sdk.Stop {
			t.Fatalf("result = %v, %v", result, err)
		}
		if got := env.sender.last().Message[0].Data["text"]; got != daily(env.now, env.account, env.user) {
			t.Fatalf("compress failure fallback = %q", got)
		}
	})

	t.Run("template_error", func(t *testing.T) {
		env := newTestEnv(t)
		saved := signTemplate
		signTemplate = nil
		defer func() { signTemplate = saved }()
		result, err := env.renderSign()
		if err != nil || result != sdk.Stop {
			t.Fatalf("result = %v, %v", result, err)
		}
		if got := env.sender.last().Message[0].Data["text"]; got != daily(env.now, env.account, env.user) {
			t.Fatalf("template fallback = %q", got)
		}
	})

	t.Run("large_png_compresses_to_jpeg", func(t *testing.T) {
		env := newTestEnv(t)
		large := noisyPNG(320, 320)
		if len(large) <= pluginkit.MaxCardBytes {
			t.Fatalf("fixture png = %d bytes, want > %d", len(large), pluginkit.MaxCardBytes)
		}
		env.renderer.data = large
		result, err := env.renderSign()
		if err != nil || result != sdk.Stop {
			t.Fatalf("result = %v, %v", result, err)
		}
		decoded, format, err := pluginkit.DecodeCardBytes(env.sender.last().Message[0])
		if err != nil {
			t.Fatal(err)
		}
		if format != "jpeg" || len(decoded) > pluginkit.MaxCardBytes {
			t.Fatalf("compressed format=%s size=%d", format, len(decoded))
		}
	})

	t.Run("invalid_background_dropped", func(t *testing.T) {
		env := newTestEnv(t)
		env.bgEnabled = true
		env.bg = BackgroundImage{
			URI:          `data:image/png;base64,AAAA");}body{`,
			Original:     testPNG(),
			OriginalMIME: "image/png",
		}
		result, err := env.renderSign()
		if err != nil || result != sdk.Stop {
			t.Fatalf("result = %v, %v", result, err)
		}
		html := env.renderer.snapshot()[0].HTML
		if bytes.Contains([]byte(html), []byte(`class="card has-hero"`)) || bytes.Contains([]byte(html), []byte("AAAA\"")) {
			t.Fatal("invalid background URI leaked into card")
		}
		if _, err := env.store.Get(context.Background(), pluginkit.OriginImageKey(hex.EncodeToString(sha256Sum(testPNG())))); err == nil {
			t.Fatal("invalid background stored original bytes")
		}
	})

	t.Run("disabled_and_malformed_config", func(t *testing.T) {
		env := newTestEnv(t)
		result, err := env.call("rhythmsign.daily", env.context("#pgr今日人品", mapConfigView{"enabled": json.RawMessage("false")}))
		if err != nil || result != sdk.Next || len(env.sender.snapshot()) != 0 || len(env.renderer.snapshot()) != 0 {
			t.Fatalf("disabled result = %v, %v", result, err)
		}
		result, err = env.call("rhythmsign.daily", env.context("#pgr今日人品", mapConfigView{"enabled": json.RawMessage("not-json"), "use_picture": json.RawMessage("bad")}))
		if err != nil || result != sdk.Stop || len(env.renderer.snapshot()) != 1 {
			t.Fatalf("malformed config result = %v, %v renders=%d", result, err, len(env.renderer.snapshot()))
		}
	})
}

func sha256Sum(data []byte) []byte {
	sum := sha256.Sum256(data)
	return sum[:]
}

func TestLocationDrivesLocalDayAndGradeLevels(t *testing.T) {
	instant := time.Date(2026, 12, 15, 16, 30, 0, 0, time.UTC)
	loc := time.FixedZone("CST", 8*3600)
	senderEast := &cardSender{}
	east := plugin{now: func() time.Time { return instant }, loc: loc}
	eastRouter := newMultiRuleRouter()
	if err := east.Register(eastRouter); err != nil {
		t.Fatal(err)
	}
	ctx := &sdk.Context{
		Event:   &sdk.Event{SelfID: 1, UserID: 2, Message: []sdk.Segment{sdk.Text("#pgr今日人品")}},
		Sender:  senderEast,
		Runtime: sdk.RuntimeContext{AccountID: 1},
		Config:  testConfig(true, false),
	}
	result, err := eastRouter.handlers["rhythmsign.daily"](context.Background(), ctx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("east daily = %v, %v", result, err)
	}
	eastText, _ := senderEast.last().Message[0].Data["text"].(string)
	if !bytes.Contains([]byte(eastText), []byte("2026-12-16")) || eastText != daily(instant.In(loc), 1, 2) {
		t.Fatalf("east text = %q", eastText)
	}
	senderUTC := &cardSender{}
	utc := plugin{now: func() time.Time { return instant }, loc: time.UTC}
	utcRouter := newMultiRuleRouter()
	if err := utc.Register(utcRouter); err != nil {
		t.Fatal(err)
	}
	ctx.Sender = senderUTC
	result, err = utcRouter.handlers["rhythmsign.daily"](context.Background(), ctx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("utc daily = %v, %v", result, err)
	}
	utcText, _ := senderUTC.last().Message[0].Data["text"].(string)
	if !bytes.Contains([]byte(utcText), []byte("2026-12-15")) || utcText != daily(instant.In(time.UTC), 1, 2) {
		t.Fatalf("utc text = %q", utcText)
	}

	grades := []struct {
		score int
		want  string
		level int
	}{
		{0, "先歇一会", 0}, {5, "先歇一会", 1}, {19, "先歇一会", 2}, {20, "慢慢找拍", 2},
		{39, "慢慢找拍", 4}, {40, "需要热身", 4}, {54, "需要热身", 5}, {55, "稳步发挥", 6},
		{69, "稳步发挥", 7}, {70, "状态在线", 7}, {84, "状态在线", 8}, {85, "手感火热", 9},
		{94, "手感火热", 9}, {95, "天选节拍", 10}, {100, "天选节拍", 10},
	}
	for _, testCase := range grades {
		if got := gradeFor(testCase.score); got != testCase.want {
			t.Fatalf("gradeFor(%d) = %q, want %q", testCase.score, got, testCase.want)
		}
		if got := levelFor(testCase.score); got != testCase.level || got < 0 || got > 10 {
			t.Fatalf("levelFor(%d) = %d, want %d", testCase.score, got, testCase.level)
		}
	}
	for n := 0; n <= 100; n++ {
		if level := levelFor(n); level < 0 || level > 10 {
			t.Fatalf("levelFor(%d) out of range: %d", n, level)
		}
	}
}

func TestSignCardHTMLIsEscapedOffline(t *testing.T) {
	if signTemplateErr != nil {
		t.Fatal(signTemplateErr)
	}
	malicious := `"><img src=x onerror=alert(1)><script>alert("x")</script>`
	view := buildSignCardView(signData{
		Date:  "2026-12-15",
		Score: 92,
		Grade: malicious,
		Level: 9,
		Good:  malicious,
		Avoid: malicious,
		Note:  malicious,
		Text:  "fallback",
	}, `data:image/png;base64,AAAA");}body{background:url(http://evil)`, signStyle)
	page, err := signTemplate.Render(view)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains([]byte(page), []byte("<script>")) || bytes.Contains([]byte(page), []byte("<img")) {
		t.Fatal("unescaped HTML leaked")
	}
	if !bytes.Contains([]byte(page), []byte("&lt;script&gt;")) {
		t.Fatal("escaped script text missing")
	}
	if bytes.Contains([]byte(page), []byte(`style="`)) {
		t.Fatal("inline style attribute present")
	}
	for _, banned := range []string{"http://", "https://", "evil", "background-image: url(", `class="card has-hero"`} {
		if bytes.Contains([]byte(page), []byte(banned)) {
			t.Fatalf("malicious background leaked %q", banned)
		}
	}
	if !bytes.Contains([]byte(page), []byte(".hero-bg { background-image: none; }")) {
		t.Fatal("neutralised hero CSS missing")
	}
	valid := buildSignCardView(buildSignData(time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC), 1, 2), "data:image/png;base64,AAAA", signStyle)
	page, err = signTemplate.Render(valid)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains([]byte(page), []byte(`class="card has-hero"`)) || !bytes.Contains([]byte(page), []byte(`background-image: url("data:image/png;base64,AAAA")`)) {
		t.Fatal("valid hero data URI missing")
	}
	if bytes.Contains([]byte(page), []byte("http://")) || bytes.Contains([]byte(page), []byte("https://")) {
		t.Fatal("valid card contains network URL")
	}
}
