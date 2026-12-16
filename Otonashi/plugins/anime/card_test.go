package anime

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"strings"
	"sync"
	"sync/atomic"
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
	return append(json.RawMessage(nil), raw...), ok
}

type fakeCardRenderer struct {
	mu       sync.Mutex
	requests []sdk.RenderRequest
	outcome  func(sdk.RenderRequest) sdk.RenderOutcome
}

func (f *fakeCardRenderer) Render(_ context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	f.mu.Lock()
	f.requests = append(f.requests, request)
	f.mu.Unlock()
	return sdk.RenderImage{Data: testCardPNG(nil), Width: cardWidth, Height: request.Options.Height, Format: "png"}, nil
}

func (f *fakeCardRenderer) RenderWithFallback(_ context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	f.mu.Lock()
	f.requests = append(f.requests, request)
	outcome := f.outcome
	f.mu.Unlock()
	if outcome != nil {
		return outcome(request)
	}
	data := testCardPNG(nil)
	return sdk.RenderOutcome{Image: &sdk.RenderImage{Data: data, Width: cardWidth, Height: request.Options.Height, Format: "png"}}
}

func (f *fakeCardRenderer) snapshot() []sdk.RenderRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sdk.RenderRequest(nil), f.requests...)
}

func testCardPNG(t *testing.T) []byte {
	picture := image.NewRGBA(image.Rect(0, 0, 4, 4))
	picture.Set(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		if t != nil {
			t.Fatal(err)
		}
		return []byte{0x89, 'P', 'N', 'G'}
	}
	return buffer.Bytes()
}

type cardSender struct {
	messages []sdk.Outgoing
	replyID  int64
}

func (s *cardSender) SendMessage(_ context.Context, m sdk.Outgoing) (sdk.SendResult, error) {
	s.messages = append(s.messages, m)
	return sdk.SendResult{MessageID: s.replyID}, nil
}
func (*cardSender) DeleteMessage(context.Context, int64) error { return nil }

func registerCardPlugin(t *testing.T, p *plugin) *recordingRouter {
	t.Helper()
	router := &recordingRouter{}
	if err := p.Register(router); err != nil {
		t.Fatal(err)
	}
	return router
}

func calendarFixtureJSON(t *testing.T, weekdayID, entries int) string {
	t.Helper()
	items := make([]map[string]any, 0, entries)
	for index := 0; index < entries; index++ {
		items = append(items, map[string]any{
			"name":    "原名" + string(rune('A'+index%26)),
			"name_cn": "通用番剧",
			"rating":  map[string]any{"score": 8.0},
		})
	}
	payload, err := json.Marshal([]map[string]any{{
		"weekday": map[string]any{"id": weekdayID},
		"items":   items,
	}})
	if err != nil {
		t.Fatal(err)
	}
	return string(payload)
}

func TestCardHeightModel(t *testing.T) {
	if got := cardFixedHeight(); got != 226 {
		t.Fatalf("cardFixedHeight = %d, want 226", got)
	}
	cases := []struct {
		total, entries int
		want           int
	}{
		{0, 0, 340},
		{1, 1, 282},
		{10, 10, 840},
		{18, 18, 1336},
		{20, 18, 1336},
	}
	for _, testCase := range cases {
		data := calendarData{Total: testCase.total}
		for index := 0; index < testCase.entries; index++ {
			data.Entries = append(data.Entries, calendarEntry{Title: "番剧"})
		}
		if got := cardHeight(data); got != testCase.want {
			t.Fatalf("cardHeight(total=%d, entries=%d) = %d, want %d", testCase.total, testCase.entries, got, testCase.want)
		}
		view := buildCalendarCardView(data, "", calendarStyle)
		if view.Height != testCase.want {
			t.Fatalf("view height = %d, want %d", view.Height, testCase.want)
		}
		if got := len(view.Rows); got != testCase.entries {
			t.Fatalf("view rows = %d, want %d", got, testCase.entries)
		}
	}
	if got := cardSummaryText(calendarData{Date: "12-15", FullWeekday: "星期二"}); got != "12-15 · 星期二 · 今日暂无更新" {
		t.Fatalf("empty summary = %q", got)
	}
	if got := cardSummaryText(calendarData{Date: "12-15", FullWeekday: "星期二", Total: 10}); got != "12-15 · 星期二 · 今日收录 10 部" {
		t.Fatalf("10 summary = %q", got)
	}
	if got := cardSummaryText(calendarData{Date: "12-15", FullWeekday: "星期二", Total: 20}); got != "12-15 · 星期二 · 共 20 部（展示前 18 部）" {
		t.Fatalf("20 summary = %q", got)
	}
}

func TestCardHTMLIsEscapedOfflineAndHasNoInlineStyle(t *testing.T) {
	if templateErr != nil {
		t.Fatal(templateErr)
	}
	data := calendarData{
		Date: "12-15", Weekday: "周二", FullWeekday: "星期二", Total: 2,
		Entries: []calendarEntry{
			{Title: `<script>alert("x")</script>`, Subtitle: `"><img src=x onerror=alert(1)>`, Score: 8.2},
			{Title: `正常番剧`, Score: 0},
		},
	}
	view := buildCalendarCardView(data, `data:image/png;base64,AAAA");}body{background:url(http://evil)`, calendarStyle)
	page, err := calendarTemplate.Render(view)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(page, "<script>") || strings.Contains(page, "<img") {
		t.Fatal("unescaped HTML leaked into the card")
	}
	if !strings.Contains(page, "&lt;script&gt;") || !strings.Contains(page, "&lt;img src=x onerror=alert(1)&gt;") {
		t.Fatal("expected escaped title and subtitle")
	}
	if strings.Contains(page, `style="`) {
		t.Fatal("card template contains inline style attributes")
	}
	for _, banned := range []string{"http://", "https://", "evil", "background-image: url("} {
		if strings.Contains(page, banned) {
			t.Fatalf("malicious background URI leaked into the card: %q", banned)
		}
	}
	if view.HasHero() || string(view.HeroCSS()) != ".hero-bg { background-image: none; }" {
		t.Fatal("invalid background URI was accepted")
	}

	valid := buildCalendarCardView(data, "data:image/png;base64,AAAA", calendarStyle)
	page, err = calendarTemplate.Render(valid)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(page, `class="card has-hero"`) || !strings.Contains(page, `background-image: url("data:image/png;base64,AAAA")`) {
		t.Fatal("valid hero data URI was not injected")
	}
	if strings.Contains(page, "http://") || strings.Contains(page, "https://") {
		t.Fatal("valid card references a network URL")
	}
}

func TestValidDataURIWhitelist(t *testing.T) {
	for _, uri := range []string{
		"data:image/png;base64,AAAA",
		"data:image/jpeg;base64,/9j/AA==",
		"data:image/gif;base64,R0lGOD==",
		"data:image/webp;base64,UklGRg==",
	} {
		if !validDataURI(uri) {
			t.Fatalf("rejected valid data URI %q", uri)
		}
	}
	for _, uri := range []string{
		"",
		"http://example.invalid/a.png",
		"data:text/html;base64,AAAA",
		"data:image/svg+xml;base64,AAAA",
		`data:image/png;base64,AAAA");}body{`,
		"data:image/png;base64,AA AA",
		"data:image/png,AAAA",
		"data:image/png;base64,",
	} {
		if validDataURI(uri) {
			t.Fatalf("accepted invalid data URI %q", uri)
		}
	}
}

func TestRenderCardWritesOriginAndOriginCommands(t *testing.T) {
	fixedNow := time.Date(2026, 12, 15, 10, 0, 0, 0, time.FixedZone("CST", 8*3600)) // Tuesday -> weekday id 2
	store := storage.NewMemory().Scope(PluginID)
	original := []byte{0x89, 'P', 'N', 'G', 1, 2, 3, 4}
	uri := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte{9, 9, 9})
	var backgroundCalls atomic.Int32
	background := func(_ context.Context, request BackgroundImageRequest) BackgroundImage {
		backgroundCalls.Add(1)
		if request.AccountID != 10 || request.GroupID != 100 || request.UserID != 20 || request.Store != store {
			t.Errorf("background request = %+v", request)
		}
		return BackgroundImage{URI: uri, Original: original, OriginalMIME: "image/png"}
	}
	p := NewWithOptions(Options{
		Now:                       func() time.Time { return fixedNow },
		Location:                  fixedNow.Location(),
		BackgroundImageWithOrigin: background,
	}).(*plugin)
	f := &transport{body: calendarFixtureJSON(t, 2, 10)}
	p.client.Transport = f
	router := registerCardPlugin(t, p)
	renderer := &fakeCardRenderer{}
	sender := &cardSender{replyID: 777}
	event := &sdk.Event{
		SelfID: 10, MessageType: "group", GroupID: 100, UserID: 20, MessageID: 501,
		Message: []sdk.Segment{sdk.Text("#今日番剧")},
	}
	c := &sdk.Context{
		Store: store, Render: renderer, Sender: sender,
		Runtime: sdk.RuntimeContext{AccountID: 10, GroupID: 100},
		Event:   event,
	}
	result, err := router.handlers["anime.today"](t.Context(), c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("handleToday = %v, %v; want Stop, nil", result, err)
	}
	if len(sender.messages) != 1 || len(sender.messages[0].Message) != 1 || sender.messages[0].Message[0].Type != "image" {
		t.Fatalf("reply = %+v", sender.messages)
	}
	if _, _, err := pluginkit.DecodeCardBytes(sender.messages[0].Message[0]); err != nil {
		t.Fatalf("image segment is not inline base64: %v", err)
	}
	requests := renderer.snapshot()
	if len(requests) != 1 {
		t.Fatalf("render requests = %d, want 1", len(requests))
	}
	request := requests[0]
	wantHeight := cardFixedHeight() + stackHeight(10, cardRowHeight, cardRowGap)
	if request.Options.Width != cardWidth || request.Options.Height != wantHeight ||
		request.Options.DeviceScaleFactor != cardScale || request.Options.WaitUntil != sdk.WaitDocumentStable ||
		request.Options.WaitSelector != "#ready" || !request.Options.OmitBackground || request.Options.CaptureSelector != ".card" {
		t.Fatalf("render options = %+v", request.Options)
	}
	for _, want := range []string{"has-hero", `background-image: url("` + uri + `")`, "今日番剧", "通用番剧", "ANIME CALENDAR", "来源 · Bangumi 放送日历"} {
		if !strings.Contains(request.HTML, want) {
			t.Fatalf("card HTML missing %q", want)
		}
	}
	if backgroundCalls.Load() != 1 {
		t.Fatalf("background calls = %d, want 1", backgroundCalls.Load())
	}

	// Explicit #查看原图 with a quoted card returns the original illustration.
	for _, text := range []string{"#查看原图", "查看原图"} {
		originSender := &cardSender{}
		originEvent := &sdk.Event{
			SelfID: 10, MessageType: "group", GroupID: 100, UserID: 20, MessageID: 600 + int64(len(text)),
			Message: []sdk.Segment{
				{Type: "reply", Data: map[string]any{"id": "777"}},
				sdk.Text(text),
			},
		}
		originCtx := &sdk.Context{
			Store: store, Sender: originSender,
			Runtime: sdk.RuntimeContext{AccountID: 10, GroupID: 100},
			Event:   originEvent,
		}
		result, err := router.handlers["anime.origin"](t.Context(), originCtx)
		if err != nil || result != sdk.Stop {
			t.Fatalf("%q origin = %v, %v; want Stop, nil", text, result, err)
		}
		if len(originSender.messages) != 1 {
			t.Fatalf("%q origin messages = %+v", text, originSender.messages)
		}
		segments := originSender.messages[0].Message
		if len(segments) == 0 {
			t.Fatalf("%q origin reply lost its content", text)
		}
		last := segments[len(segments)-1]
		decoded, _, err := pluginkit.DecodeCardBytes(last)
		if err != nil || !bytes.Equal(decoded, original) {
			t.Fatalf("%q origin image mismatch: err=%v decoded=%v", text, err, decoded)
		}
	}
}

func TestOriginCommandDisabledWithoutProvider(t *testing.T) {
	p := New().(*plugin)
	p.client.Transport = &transport{body: calendarFixtureJSON(t, 2, 1)}
	router := registerCardPlugin(t, p)
	sender := &cardSender{}
	event := &sdk.Event{
		SelfID: 10, MessageType: "group", GroupID: 100, UserID: 20, MessageID: 700,
		Message: []sdk.Segment{sdk.Text("#查看原图")},
	}
	c := &sdk.Context{Sender: sender, Runtime: sdk.RuntimeContext{AccountID: 10, GroupID: 100}, Event: event}
	result, err := router.handlers["anime.origin"](t.Context(), c)
	if err != nil || result != sdk.Next {
		t.Fatalf("origin without provider = %v, %v; want Next, nil", result, err)
	}
	if len(sender.messages) != 0 {
		t.Fatalf("origin without provider replied: %+v", sender.messages)
	}
}

func TestUsePictureFalseAndFallbackPaths(t *testing.T) {
	fixedNow := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	newPlugin := func(t *testing.T, renderer sdk.Renderer) (*plugin, *recordingRouter, *transport) {
		t.Helper()
		p := NewWithOptions(Options{Now: func() time.Time { return fixedNow }, Location: time.UTC}).(*plugin)
		f := &transport{body: calendarFixtureJSON(t, 2, 3)}
		p.client.Transport = f
		_ = renderer
		router := registerCardPlugin(t, p)
		return p, router, f
	}
	run := func(t *testing.T, p *plugin, router *recordingRouter, renderer sdk.Renderer, view sdk.ConfigView) (*cardSender, sdk.Result, error, *fakeCardRenderer) {
		t.Helper()
		sender := &cardSender{}
		fake, _ := renderer.(*fakeCardRenderer)
		event := &sdk.Event{
			SelfID: 10, MessageType: "group", GroupID: 100, UserID: 20, MessageID: 801,
			Message: []sdk.Segment{sdk.Text("#今日番剧")},
		}
		c := &sdk.Context{
			Sender: sender, Render: renderer,
			Runtime: sdk.RuntimeContext{AccountID: 10, GroupID: 100},
			Event:   event, Config: view,
		}
		result, err := router.handlers["anime.today"](t.Context(), c)
		return sender, result, err, fake
	}
	textOf := func(sender *cardSender) string {
		t.Helper()
		if len(sender.messages) != 1 || len(sender.messages[0].Message) != 1 {
			t.Fatalf("expected one text message, got %+v", sender.messages)
		}
		text, _ := sender.messages[0].Message[0].Data["text"].(string)
		return text
	}

	t.Run("use_picture false", func(t *testing.T) {
		renderer := &fakeCardRenderer{}
		p, router, f := newPlugin(t, renderer)
		sender, result, err, _ := run(t, p, router, renderer, mapConfigView{"use_picture": json.RawMessage("false")})
		if err != nil || result != sdk.Stop {
			t.Fatalf("result = %v, %v", result, err)
		}
		if got := textOf(sender); !strings.Contains(got, "【今日番剧】") || !strings.Contains(got, "通用番剧") {
			t.Fatalf("fallback text = %q", got)
		}
		if len(renderer.snapshot()) != 0 || f.calls.Load() != 1 {
			t.Fatalf("render calls=%d fetch calls=%d", len(renderer.snapshot()), f.calls.Load())
		}
	})
	t.Run("nil renderer", func(t *testing.T) {
		p, router, _ := newPlugin(t, nil)
		sender, result, err, _ := run(t, p, router, nil, nil)
		if err != nil || result != sdk.Stop || !strings.Contains(textOf(sender), "【今日番剧】") {
			t.Fatalf("nil renderer fallback = %q, %v, %v", textOf(sender), result, err)
		}
	})
	t.Run("renderer fails", func(t *testing.T) {
		renderer := &fakeCardRenderer{outcome: func(sdk.RenderRequest) sdk.RenderOutcome {
			return sdk.RenderOutcome{Text: "backend refused"}
		}}
		p, router, _ := newPlugin(t, renderer)
		sender, result, err, _ := run(t, p, router, renderer, nil)
		if err != nil || result != sdk.Stop || !strings.Contains(textOf(sender), "【今日番剧】") {
			t.Fatalf("render failure fallback = %q, %v, %v", textOf(sender), result, err)
		}
		if len(renderer.snapshot()) != 1 {
			t.Fatalf("render calls = %d", len(renderer.snapshot()))
		}
	})
	t.Run("compress fails", func(t *testing.T) {
		garbage := bytes.Repeat([]byte{0xFF}, pluginkit.MaxCardBytes+1)
		renderer := &fakeCardRenderer{outcome: func(sdk.RenderRequest) sdk.RenderOutcome {
			return sdk.RenderOutcome{Image: &sdk.RenderImage{Data: garbage, Width: cardWidth, Height: 500, Format: "png"}}
		}}
		p, router, _ := newPlugin(t, renderer)
		sender, result, err, _ := run(t, p, router, renderer, nil)
		if err != nil || result != sdk.Stop || !strings.Contains(textOf(sender), "【今日番剧】") {
			t.Fatalf("compress failure fallback = %q, %v, %v", textOf(sender), result, err)
		}
	})
}

func TestUsePictureHotToggleWithinCache(t *testing.T) {
	fixedNow := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	store := storage.NewMemory().Scope(PluginID)
	var backgroundCalls atomic.Int32
	uri := "data:image/png;base64,AAAA"
	p := NewWithOptions(Options{
		Now:      func() time.Time { return fixedNow },
		Location: time.UTC,
		BackgroundImageWithOrigin: func(context.Context, BackgroundImageRequest) BackgroundImage {
			backgroundCalls.Add(1)
			return BackgroundImage{URI: uri, Original: []byte{1}, OriginalMIME: "image/png"}
		},
	}).(*plugin)
	f := &transport{body: calendarFixtureJSON(t, 2, 10)}
	p.client.Transport = f
	router := registerCardPlugin(t, p)
	renderer := &fakeCardRenderer{}
	sender := &cardSender{}
	call := func(usePicture bool) *sdk.Outgoing {
		t.Helper()
		raw := json.RawMessage("false")
		if usePicture {
			raw = json.RawMessage("true")
		}
		event := &sdk.Event{
			SelfID: 10, MessageType: "group", GroupID: 100, UserID: 20,
			Message: []sdk.Segment{sdk.Text("#今日番剧")},
		}
		c := &sdk.Context{
			Store: store, Render: renderer, Sender: sender,
			Runtime: sdk.RuntimeContext{AccountID: 10, GroupID: 100},
			Event:   event, Config: mapConfigView{"use_picture": raw},
		}
		if result, err := router.handlers["anime.today"](t.Context(), c); err != nil || result != sdk.Stop {
			t.Fatalf("handleToday(use_picture=%v) = %v, %v", usePicture, result, err)
		}
		return &sender.messages[len(sender.messages)-1]
	}
	first := call(true)
	if first.Message[0].Type != "image" {
		t.Fatalf("first reply type = %q, want image", first.Message[0].Type)
	}
	if f.calls.Load() != 1 || len(renderer.snapshot()) != 1 || backgroundCalls.Load() != 1 {
		t.Fatalf("after image: fetch=%d render=%d background=%d", f.calls.Load(), len(renderer.snapshot()), backgroundCalls.Load())
	}
	second := call(false)
	if second.Message[0].Type != "text" {
		t.Fatalf("second reply type = %q, want text", second.Message[0].Type)
	}
	if text, _ := second.Message[0].Data["text"].(string); !strings.Contains(text, "【今日番剧】") {
		t.Fatalf("text fallback = %q", text)
	}
	if f.calls.Load() != 1 || len(renderer.snapshot()) != 1 || backgroundCalls.Load() != 1 {
		t.Fatalf("after text toggle: fetch=%d render=%d background=%d (cache should skip fetch, no render)", f.calls.Load(), len(renderer.snapshot()), backgroundCalls.Load())
	}
	third := call(true)
	if third.Message[0].Type != "image" {
		t.Fatalf("third reply type = %q, want image", third.Message[0].Type)
	}
	if f.calls.Load() != 1 || len(renderer.snapshot()) != 2 || backgroundCalls.Load() != 2 {
		t.Fatalf("after toggle back: fetch=%d render=%d background=%d", f.calls.Load(), len(renderer.snapshot()), backgroundCalls.Load())
	}
}

func TestConfigSchemaAndCapabilities(t *testing.T) {
	p := New().(*plugin)
	descriptor := p.Descriptor()
	if descriptor.ID != PluginID || descriptor.Priority != 46 {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	capabilities := map[sdk.Capability]bool{}
	for _, capability := range descriptor.Capabilities {
		capabilities[capability] = true
	}
	for _, want := range []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityRender, sdk.CapabilityStorage} {
		if !capabilities[want] {
			t.Fatalf("capabilities = %v, missing %q", descriptor.Capabilities, want)
		}
	}
	if len(descriptor.Capabilities) != 3 {
		t.Fatalf("capabilities = %v, want exactly messages/render/storage", descriptor.Capabilities)
	}
	schema := p.ConfigSchema()
	if err := schema.Validate(); err != nil {
		t.Fatalf("schema invalid: %v", err)
	}
	fields := map[string]sdk.ConfigField{}
	for _, field := range schema.Fields {
		fields[field.Key] = field
	}
	enabled, ok := fields["enabled"]
	if !ok || enabled.Kind != sdk.ConfigFieldBool || enabled.Default != true || enabled.Title == "" || enabled.Description == "" {
		t.Fatalf("enabled field = %+v", enabled)
	}
	usePicture, ok := fields["use_picture"]
	if !ok || usePicture.Kind != sdk.ConfigFieldBool || usePicture.Default != true || usePicture.Title != "图片卡片" || usePicture.Description == "" {
		t.Fatalf("use_picture field = %+v", usePicture)
	}
	if len(schema.Fields) != 2 {
		t.Fatalf("schema fields = %d, want 2", len(schema.Fields))
	}
}
