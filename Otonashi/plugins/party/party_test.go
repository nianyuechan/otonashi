package party

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"image/png"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestDescriptorAndConfigSchema(t *testing.T) {
	p := New()
	descriptor := p.Descriptor()
	if descriptor.ID != "party" || descriptor.Version != "1.0.0" || descriptor.Priority != 49 {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	if descriptor.Priority < 40 || descriptor.Priority > 49 {
		t.Fatalf("priority %d outside extension range 40..49", descriptor.Priority)
	}
	caps := map[sdk.Capability]bool{}
	for _, capability := range descriptor.Capabilities {
		caps[capability] = true
	}
	if len(descriptor.Capabilities) != 3 || !caps[sdk.CapabilityMessages] || !caps[sdk.CapabilityRender] || !caps[sdk.CapabilityStorage] {
		t.Fatalf("capabilities = %v, want messages/render/storage", descriptor.Capabilities)
	}
	if len(descriptor.Events) != 1 || descriptor.Events[0] != "message" {
		t.Fatalf("events = %v", descriptor.Events)
	}

	provider, ok := p.(sdk.ConfigSchemaProvider)
	if !ok {
		t.Fatal("plugin does not implement ConfigSchemaProvider")
	}
	schema := provider.ConfigSchema()
	if err := schema.Validate(); err != nil {
		t.Fatalf("schema Validate: %v", err)
	}
	wantKeys := []string{"enabled", "use_picture", "dice_enabled", "guess_enabled", "trivia_enabled", "story_enabled"}
	wantTitles := []string{"启用", "图片卡片", "大话骰开关", "你说我猜开关", "一站到底开关", "故事接龙开关"}
	if len(schema.Fields) != len(wantKeys) {
		t.Fatalf("schema fields = %d, want %d", len(schema.Fields), len(wantKeys))
	}
	for index, field := range schema.Fields {
		if field.Key != wantKeys[index] || field.Kind != sdk.ConfigFieldBool || field.Default != true {
			t.Fatalf("field %d = %+v", index, field)
		}
		if field.Title != wantTitles[index] || strings.TrimSpace(field.Description) == "" {
			t.Fatalf("field %s metadata = %+v", field.Key, field)
		}
	}
}

func TestRegisterRulesAndTask(t *testing.T) {
	h := newHarness(t)
	if len(h.router.rules) != 28 {
		t.Fatalf("rules = %d, want 28", len(h.router.rules))
	}
	expected := []string{
		"party.help", "party.origin",
		"party.dice.lobby", "party.dice.join", "party.dice.begin", "party.dice.look", "party.dice.bid", "party.dice.open", "party.dice.abort", "party.dice.rules",
		"party.guess.lobby", "party.guess.join", "party.guess.begin", "party.guess.peek", "party.guess.swap", "party.guess.answer", "party.guess.skip", "party.guess.abort",
		"party.trivia.lobby", "party.trivia.join", "party.trivia.begin", "party.trivia.answer", "party.trivia.abort",
		"party.story.lobby", "party.story.join", "party.story.begin", "party.story.write", "party.story.abort",
	}
	for _, id := range expected {
		rule, ok := h.router.rule(id)
		if !ok {
			t.Fatalf("missing rule %s", id)
		}
		if rule.rule.Event != "message" || rule.rule.Permission != sdk.PermissionAll || strings.TrimSpace(rule.rule.Description) == "" {
			t.Fatalf("rule %s metadata = %+v", id, rule.rule)
		}
	}
	task, ok := h.router.tasks["party.timers"]
	if !ok {
		t.Fatal("missing party.timers task")
	}
	if task.task.Every != 5*time.Second {
		t.Fatalf("task interval = %v, want 5s", task.task.Every)
	}
	if len(h.router.tasks) != 1 {
		t.Fatalf("tasks = %d, want 1", len(h.router.tasks))
	}
	if _, ok := h.router.tasks["party.timers"]; !ok {
		t.Fatal("party.timers not registered")
	}
}

func TestRulePatternsMatchExpectedCommands(t *testing.T) {
	h := newHarness(t)
	cases := []struct {
		text string
		want string
	}{
		{"#派对帮助", "party.help"},
		{"#查看原图", "party.origin"},
		{"#发起大话骰", "party.dice.lobby"},
		{"#大话骰", "party.dice.lobby"},
		{"#加入大话骰", "party.dice.join"},
		{"#开始大话骰", "party.dice.begin"},
		{"#看骰子", "party.dice.look"},
		{"#叫 3个4", "party.dice.bid"},
		{"#叫骰 4 个 2斋", "party.dice.bid"},
		{"#叫 5个6飞", "party.dice.bid"},
		{"#开蛊", "party.dice.open"},
		{"#结束大话骰", "party.dice.abort"},
		{"#大话骰规则", "party.dice.rules"},
		{"#发起你说我猜", "party.guess.lobby"},
		{"#你说我猜", "party.guess.lobby"},
		{"#加入你说我猜", "party.guess.join"},
		{"#开始你说我猜", "party.guess.begin"},
		{"#看题目", "party.guess.peek"},
		{"#换词", "party.guess.swap"},
		{"#猜 苹果", "party.guess.answer"},
		{"#猜测 Apple", "party.guess.answer"},
		{"#跳过本词", "party.guess.skip"},
		{"#结束你说我猜", "party.guess.abort"},
		{"#发起一站到底", "party.trivia.lobby"},
		{"#一站到底", "party.trivia.lobby"},
		{"#加入一站到底", "party.trivia.join"},
		{"#开始一站到底", "party.trivia.begin"},
		{"#答 a", "party.trivia.answer"},
		{"#答 D", "party.trivia.answer"},
		{"#结束一站到底", "party.trivia.abort"},
		{"#发起故事接龙", "party.story.lobby"},
		{"#故事接龙", "party.story.lobby"},
		{"#加入故事接龙", "party.story.join"},
		{"#开始故事接龙", "party.story.begin"},
		{"#续写 从前有座山", "party.story.write"},
		{"#讲述 从前有座山", "party.story.write"},
		{"#结束故事接龙", "party.story.abort"},
	}
	for _, testCase := range cases {
		matched := ""
		count := 0
		for _, item := range h.router.rules {
			if item.pattern.MatchString(testCase.text) {
				matched = item.rule.ID
				count++
			}
		}
		if matched != testCase.want || count != 1 {
			t.Fatalf("text %q matched %q (%d matches), want %q", testCase.text, matched, count, testCase.want)
		}
	}
	for _, text := range []string{"#猜拳", "/猜成语"} {
		if guessAnswerPattern.MatchString(text) {
			t.Fatalf("ambiguous answer %s", text)
		}
	}
	if got := guessAnswerPattern.FindStringSubmatch("#猜测 Apple"); len(got) != 2 || got[1] != "Apple" {
		t.Fatal("answer prefix included in guess")
	}
	// Bare origin form is registered with the shared pattern as well.
	if !regexp.MustCompile(pluginkit.OriginPattern).MatchString("查看原图") {
		t.Fatal("shared origin pattern does not match bare 查看原图")
	}
}

func TestConfigDefaultsGatesAndSwitches(t *testing.T) {
	if got := readBool(nil, "enabled"); !got {
		t.Fatal("nil view should default true")
	}
	for _, raw := range []string{`"not-a-bool"`, `123`, `{"a":1}`} {
		if got := readBool(mapConfigView{"enabled": []byte(raw)}, "enabled"); !got {
			t.Fatalf("malformed %s should default true", raw)
		}
	}
	if got := readBool(mapConfigView{"dice_enabled": []byte("false")}, "dice_enabled"); got {
		t.Fatal("explicit false should win")
	}
	cfg := configFor(nil)
	if !cfg.Enabled || !cfg.UsePicture || !cfg.DiceEnabled || !cfg.GuessEnabled || !cfg.TriviaEnabled || !cfg.StoryEnabled {
		t.Fatalf("default config = %+v", cfg)
	}
	if !gameEnabled(cfg, "help") || !gameEnabled(cfg, "dice") {
		t.Fatal("default config should enable help and games")
	}
	cfg.Enabled = false
	if gameEnabled(cfg, "dice") || gameEnabled(cfg, "help") {
		t.Fatal("disabled master switch must gate every kind")
	}

	h := newHarness(t)
	// Master switch off: silent, no messages.
	h.setConfigBool("enabled", false)
	result, err := h.send(10001, testGroup, "#派对帮助")
	mustSilent(t, result, err)
	result, err = h.send(10001, testGroup, "#发起大话骰")
	mustSilent(t, result, err)
	if h.sender.count() != 0 {
		t.Fatalf("disabled plugin replied: %v", allTexts(h.sender))
	}

	// Split switch: dice off, story on.
	h.setConfigBool("enabled", true)
	h.setConfigBool("dice_enabled", false)
	result, err = h.send(10001, testGroup, "#发起大话骰")
	mustSilent(t, result, err)
	if h.sender.count() != 0 {
		t.Fatal("disabled dice game replied")
	}
	result, err = h.send(10001, testGroup, "#发起故事接龙")
	mustStop(t, result, err)
	mustContain(t, lastText(h.sender), "已创建故事接龙大厅")

	// use_picture false forces text fallback even with renderer installed.
	h.installRenderer()
	h.setConfigBool("use_picture", false)
	result, err = h.send(10001, testGroup, "#派对帮助")
	mustStop(t, result, err)
	mustContain(t, lastText(h.sender), "【派对帮助】")
	if len(h.render.snapshot()) != 0 {
		t.Fatal("use_picture=false must not call the renderer")
	}

	// Higher priority command claim yields to the earlier plugin.
	h.arbiter.higher = true
	h.sender.clear()
	result, err = h.send(10001, testGroup, "#派对帮助")
	mustSilent(t, result, err)
	if h.sender.count() != 0 {
		t.Fatal("higher priority claim did not silence party")
	}
}

func TestHelpCardModelAndText(t *testing.T) {
	cfg := configFor(nil)
	view := buildHelpCardView(cfg)
	if view.Height != 716 || view.Height != helpCardHeight() {
		t.Fatalf("help height = %d, want 716", view.Height)
	}
	if len(view.Rows) != helpRowCount || helpRowCount != 8 {
		t.Fatalf("help rows = %d, want 8", len(view.Rows))
	}
	if cardFixedHeight() != 226 {
		t.Fatalf("cardFixedHeight = %d, want 226", cardFixedHeight())
	}
	if !strings.Contains(view.Summary, "大话骰") || !strings.Contains(view.Summary, "你说我猜") ||
		!strings.Contains(view.Summary, "一站到底") || !strings.Contains(view.Summary, "故事接龙") ||
		!strings.Contains(view.Summary, "图片卡片：开启") {
		t.Fatalf("help summary = %q", view.Summary)
	}
	for _, row := range view.Rows {
		if strings.TrimSpace(row.Tag) == "" || strings.TrimSpace(row.Title) == "" || strings.TrimSpace(row.Desc) == "" {
			t.Fatalf("empty help row: %+v", row)
		}
	}
	text := helpText(cfg)
	for _, want := range []string{
		"【派对帮助】", "#发起大话骰", "#叫 3个4斋", "#开蛊", "#看骰子",
		"#发起你说我猜", "#看题目", "#猜 <答案>", "#跳过本词",
		"#发起一站到底", "#答 A/B/C/D", "#发起故事接龙", "#续写 <4–160 字>",
		"#查看原图", "当前开启：大话骰 / 你说我猜 / 一站到底 / 故事接龙 · 图片卡片：开启",
	} {
		mustContain(t, text, want)
	}

	partial := Config{Enabled: true, UsePicture: false, DiceEnabled: true, StoryEnabled: true}
	partialView := buildHelpCardView(partial)
	if partialView.Height != 716 {
		t.Fatalf("partial help height = %d, want fixed 716", partialView.Height)
	}
	if partialView.Summary != "已开启：大话骰 / 故事接龙 · 图片卡片：关闭（纯文本）" {
		t.Fatalf("partial summary = %q", partialView.Summary)
	}
	off := buildHelpCardView(Config{Enabled: true, UsePicture: true})
	if off.Summary != "分玩法已全部关闭 · 图片卡片：开启" {
		t.Fatalf("all-off summary = %q", off.Summary)
	}
	mustContain(t, helpText(Config{Enabled: true}), "当前开启：无（请在控制面开启）")
}

func TestValidDataURIAndWrapCount(t *testing.T) {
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
	if got := wrapCount("", 15, 0, 632); got != 1 {
		t.Fatalf("empty wrapCount = %d, want 1", got)
	}
	if got := wrapCount("一二三四五六七八九十", 15, 0, 632); got != 1 {
		t.Fatalf("10 CJK chars wrapCount = %d, want 1", got)
	}
	// 42 CJK chars at 15px exactly fill 630px; the 43rd wraps to line two.
	if got := wrapCount(strings.Repeat("字", 42), 15, 0, 632); got != 1 {
		t.Fatalf("42 CJK wrapCount = %d, want 1", got)
	}
	if got := wrapCount(strings.Repeat("字", 43), 15, 0, 632); got != 2 {
		t.Fatalf("43 CJK wrapCount = %d, want 2", got)
	}
	// ASCII is modelled at 0.56 em: floor(632 / 8.4) = 75 chars per line.
	ascii := strings.Repeat("a", 76)
	if got := wrapCount(ascii, 15, 0, 632); got != 2 {
		t.Fatalf("76 ASCII wrapCount = %d, want 2", got)
	}
	if got := wrapCount(strings.Repeat("a", 75), 15, 0, 632); got != 1 {
		t.Fatalf("75 ASCII wrapCount = %d, want 1", got)
	}
}

func TestCardHTMLIsEscapedOfflineAndHasNoInlineStyle(t *testing.T) {
	h := newHarness(t)
	malicious := `"><img src=x onerror=alert(1)><script>alert("x")</script>`
	helpView := buildHelpCardView(configFor(nil))
	helpView.Title = malicious
	helpView.Summary = malicious
	views := []struct {
		kind string
		view cardView
	}{
		{"help", helpView},
		{"dice", buildDiceResultView(diceGame{
			Players: []dicePlayer{{UserID: 1, Name: malicious, Dice: [5]int{1, 2, 3, 4, 5}}, {UserID: 2, Name: "乙", Dice: [5]int{6, 6, 1, 2, 3}}},
			LastBid: &diceBid{Player: 1, Name: malicious, Count: 3, Face: 4, Pure: false},
		}, diceBid{Player: 1, Name: malicious, Count: 3, Face: 4, Pure: false}, 4, true, 1, malicious, 2)},
		{"score", buildScoreCardView(malicious, "TEST", "徽章", malicious, []cardRow{
			{Rank: 1, Name: malicious, Detail: malicious, Value: "9 分", Top: true, Highlight: true},
		})},
		{"story", buildStoryCardView(storyGame{
			Opening:  malicious,
			Players:  []storyPlayer{{UserID: 1, Name: malicious}, {UserID: 2, Name: "乙"}},
			Segments: []storySegment{{Round: 1, Author: 1, Name: malicious, Keyword: malicious, Text: malicious}},
		})},
	}
	badURI := `data:image/png;base64,AAAA");}body{background:url(http://evil)`
	for _, testCase := range views {
		page, height, ok := h.p.renderCardPage(testCase.kind, testCase.view, BackgroundImage{URI: badURI})
		if !ok || height <= 0 {
			t.Fatalf("%s: renderCardPage failed", testCase.kind)
		}
		if strings.Contains(page, "<script>") || strings.Contains(page, "<img") {
			t.Fatalf("%s: unescaped HTML leaked", testCase.kind)
		}
		if !strings.Contains(page, "&lt;script&gt;") {
			t.Fatalf("%s: expected escaped script text", testCase.kind)
		}
		if strings.Contains(page, `style="`) {
			t.Fatalf("%s: template contains inline style attributes", testCase.kind)
		}
		for _, banned := range []string{"http://", "https://", "evil", "background-image: url("} {
			if strings.Contains(page, banned) {
				t.Fatalf("%s: malicious background leaked %q", testCase.kind, banned)
			}
		}
		if strings.Contains(page, `class="card has-hero"`) {
			t.Fatalf("%s: invalid background set has-hero class", testCase.kind)
		}
		if !strings.Contains(page, ".hero-bg { background-image: none; }") {
			t.Fatalf("%s: missing neutralised hero CSS", testCase.kind)
		}
		if !strings.Contains(page, `id="ready"`) {
			t.Fatalf("%s: missing #ready marker", testCase.kind)
		}

		validURI := "data:image/png;base64,AAAA"
		page, _, ok = h.p.renderCardPage(testCase.kind, testCase.view, BackgroundImage{URI: validURI})
		if !ok {
			t.Fatalf("%s: renderCardPage valid background failed", testCase.kind)
		}
		if !strings.Contains(page, `class="card has-hero"`) || !strings.Contains(page, `background-image: url("data:image/png;base64,AAAA")`) {
			t.Fatalf("%s: valid hero URI not injected", testCase.kind)
		}
		if strings.Contains(page, "http://") || strings.Contains(page, "https://") {
			t.Fatalf("%s: valid card references a network URL", testCase.kind)
		}
	}
	if _, _, ok := h.p.renderCardPage("missing", buildHelpCardView(configFor(nil)), BackgroundImage{}); ok {
		t.Fatal("unknown card kind should not render")
	}
	h.p.cards.templates["help"] = nil
	if _, _, ok := h.p.renderCardPage("help", buildHelpCardView(configFor(nil)), BackgroundImage{}); ok {
		t.Fatal("nil template should not render")
	}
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

func TestCardRenderSuccessOptionsAndOriginReceipt(t *testing.T) {
	h := newHarness(t)
	renderer := h.installRenderer()
	original := testCardPNG()
	originalURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(original)
	h.backgroundFn = func(_ context.Context, request BackgroundImageRequest) BackgroundImage {
		if request.AccountID != testAccount || request.GroupID != testGroup || request.UserID != 10001 {
			t.Errorf("background request = %+v", request)
		}
		return BackgroundImage{URI: originalURI, Original: original, OriginalMIME: "image/png"}
	}

	result, err := h.send(10001, testGroup, "#派对帮助")
	mustStop(t, result, err)
	requests := renderer.snapshot()
	if len(requests) != 1 {
		t.Fatalf("render requests = %d, want 1", len(requests))
	}
	request := requests[0]
	if request.Options.Width != 760 || request.Options.Height != 716 || request.Options.DeviceScaleFactor != 2 ||
		request.Options.WaitUntil != sdk.WaitDocumentStable || request.Options.WaitSelector != "#ready" ||
		!request.Options.OmitBackground || request.Options.CaptureSelector != ".card" {
		t.Fatalf("render options = %+v", request.Options)
	}
	if !strings.Contains(request.HTML, "派对帮助") || !strings.Contains(request.HTML, `class="card has-hero"`) {
		t.Fatal("rendered help HTML missing title or hero class")
	}
	if strings.Contains(request.HTML, `style="`) || strings.Contains(request.HTML, "http://") || strings.Contains(request.HTML, "https://") {
		t.Fatal("rendered help HTML has inline style or network URL")
	}
	outgoing := h.sender.last()
	if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "image" {
		t.Fatalf("reply = %+v, want one image segment", outgoing)
	}
	decoded, format, err := pluginkit.DecodeCardBytes(outgoing.Message[0])
	if err != nil {
		t.Fatalf("DecodeCardBytes: %v", err)
	}
	if format != "png" || !bytes.Equal(decoded, original) {
		t.Fatalf("decoded card format=%s len=%d", format, len(decoded))
	}
	if len(decoded) > pluginkit.MaxCardBytes {
		t.Fatalf("outbound card %d bytes > %d", len(decoded), pluginkit.MaxCardBytes)
	}
	messageID := int64(1)
	msgRaw := h.store.raw(pluginkit.OriginMessageKey(testAccount, messageID))
	if len(msgRaw) == 0 {
		t.Fatal("origin message receipt not stored")
	}
	if h.store.raw(pluginkit.OriginImageKey(sha256Hex(original))) == nil {
		t.Fatal("origin image bytes not stored")
	}

	// Quoted #查看原图 returns the original bytes, not the screenshot.
	h.sender.clear()
	replyCtx := h.contextWithSegments(10002, testGroup, sdk.Reply(messageID), sdk.Text("#查看原图"))
	result, err = h.run(replyCtx)
	mustStop(t, result, err)
	if h.sender.count() != 1 {
		t.Fatalf("origin replies = %d, want 1", h.sender.count())
	}
	originOut := h.sender.last()
	var imageSegment sdk.Segment
	for _, segment := range originOut.Message {
		if segment.Type == "image" {
			imageSegment = segment
		}
	}
	if imageSegment.Type != "image" {
		t.Fatalf("origin reply has no image: %+v", originOut.Message)
	}
	originalBack, _, err := pluginkit.DecodeCardBytes(imageSegment)
	if err != nil || !bytes.Equal(originalBack, original) {
		t.Fatalf("origin image mismatch err=%v", err)
	}

	// Explicit #查看原图 without a quote answers with guidance.
	h.sender.clear()
	result, err = h.send(10001, testGroup, "#查看原图")
	mustStop(t, result, err)
	mustContain(t, lastText(h.sender), pluginkit.OriginNoReplyText)

	// A bare 查看原图 quoting an ordinary message stays silent.
	h.sender.clear()
	bareCtx := h.contextWithSegments(10001, testGroup, sdk.Reply(999), sdk.Text("查看原图"))
	result, err = h.run(bareCtx)
	if err != nil {
		t.Fatal(err)
	}
	if result != sdk.Next || h.sender.count() != 0 {
		t.Fatalf("bare origin without receipt replied: result=%v count=%d", result, h.sender.count())
	}
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestCardFallbackMatrix(t *testing.T) {
	fallbackTitle := "【派对帮助】"

	t.Run("use_picture_false", func(t *testing.T) {
		h := newHarness(t)
		h.setConfigBool("use_picture", false)
		renderer := h.installRenderer()
		h.useRender = true
		result, err := h.send(10001, testGroup, "#派对帮助")
		mustStop(t, result, err)
		if len(renderer.snapshot()) != 0 {
			t.Fatal("renderer called when use_picture=false")
		}
		mustContain(t, lastText(h.sender), fallbackTitle)
		if h.sender.last().Message[0].Type != "text" {
			t.Fatal("expected text fallback")
		}
	})

	t.Run("nil_renderer", func(t *testing.T) {
		h := newHarness(t)
		result, err := h.send(10001, testGroup, "#派对帮助")
		mustStop(t, result, err)
		mustContain(t, lastText(h.sender), fallbackTitle)
	})

	t.Run("render_error", func(t *testing.T) {
		h := newHarness(t)
		renderer := h.installRenderer()
		renderer.outcome = func(sdk.RenderRequest) sdk.RenderOutcome {
			return sdk.RenderOutcome{Text: "offline", Err: errors.New("renderer offline")}
		}
		result, err := h.send(10001, testGroup, "#派对帮助")
		mustStop(t, result, err)
		mustContain(t, lastText(h.sender), fallbackTitle)
		if h.store.raw(pluginkit.OriginMessageKey(testAccount, 1)) != nil {
			t.Fatal("fallback reply must not store an origin receipt")
		}
	})

	t.Run("empty_image", func(t *testing.T) {
		h := newHarness(t)
		renderer := h.installRenderer()
		renderer.outcome = func(sdk.RenderRequest) sdk.RenderOutcome {
			return sdk.RenderOutcome{Image: &sdk.RenderImage{}}
		}
		result, err := h.send(10001, testGroup, "#派对帮助")
		mustStop(t, result, err)
		mustContain(t, lastText(h.sender), fallbackTitle)
	})

	t.Run("compress_failure", func(t *testing.T) {
		h := newHarness(t)
		renderer := h.installRenderer()
		garbage := append([]byte("not-a-png"), bytes.Repeat([]byte{0xAB}, pluginkit.MaxCardBytes+16)...)
		renderer.outcome = func(sdk.RenderRequest) sdk.RenderOutcome {
			return sdk.RenderOutcome{Image: &sdk.RenderImage{Data: garbage, Format: "png"}}
		}
		result, err := h.send(10001, testGroup, "#派对帮助")
		mustStop(t, result, err)
		mustContain(t, lastText(h.sender), fallbackTitle)
	})

	t.Run("template_error", func(t *testing.T) {
		h := newHarness(t)
		h.installRenderer()
		saved := h.p.cards.templates["help"]
		h.p.cards.templates["help"] = nil
		defer func() { h.p.cards.templates["help"] = saved }()
		result, err := h.send(10001, testGroup, "#派对帮助")
		mustStop(t, result, err)
		mustContain(t, lastText(h.sender), fallbackTitle)
	})

	t.Run("large_png_compresses_to_jpeg", func(t *testing.T) {
		h := newHarness(t)
		renderer := h.installRenderer()
		large := noisyPNG(320, 320)
		if len(large) <= pluginkit.MaxCardBytes {
			t.Fatalf("test fixture PNG = %d bytes, expected > %d", len(large), pluginkit.MaxCardBytes)
		}
		renderer.data = large
		result, err := h.send(10001, testGroup, "#派对帮助")
		mustStop(t, result, err)
		outgoing := h.sender.last()
		if len(outgoing.Message) != 1 || outgoing.Message[0].Type != "image" {
			t.Fatalf("large card reply = %+v", outgoing.Message)
		}
		decoded, format, err := pluginkit.DecodeCardBytes(outgoing.Message[0])
		if err != nil {
			t.Fatal(err)
		}
		if format != "jpeg" {
			t.Fatalf("compressed format = %s, want jpeg", format)
		}
		if len(decoded) > pluginkit.MaxCardBytes {
			t.Fatalf("compressed bytes = %d > %d", len(decoded), pluginkit.MaxCardBytes)
		}
	})

	t.Run("invalid_background_is_dropped", func(t *testing.T) {
		h := newHarness(t)
		renderer := h.installRenderer()
		h.backgroundFn = func(context.Context, BackgroundImageRequest) BackgroundImage {
			return BackgroundImage{URI: `data:image/png;base64,AAAA");}body{`, Original: testCardPNG(), OriginalMIME: "image/png"}
		}
		result, err := h.send(10001, testGroup, "#派对帮助")
		mustStop(t, result, err)
		request := renderer.snapshot()[0]
		if strings.Contains(request.HTML, `class="card has-hero"`) || strings.Contains(request.HTML, "AAAA\")") {
			t.Fatal("invalid background URI leaked into rendered HTML")
		}
		if h.store.raw(pluginkit.OriginImageKey(sha256Hex(testCardPNG()))) != nil {
			t.Fatal("invalid background should not store original image bytes")
		}
	})
}

func TestHelpWithoutBackgroundProviderOriginSilent(t *testing.T) {
	h := newHarness(t)
	h.p.backgroundOrigin = nil
	h.installRenderer()
	result, err := h.send(10001, testGroup, "#派对帮助")
	mustStop(t, result, err)
	if h.sender.count() != 1 {
		t.Fatalf("messages = %d", h.sender.count())
	}
	// With no background provider the origin command is disabled and silent.
	h.sender.clear()
	replyCtx := h.contextWithSegments(10001, testGroup, sdk.Reply(1), sdk.Text("#查看原图"))
	result, err = h.run(replyCtx)
	if err != nil {
		t.Fatal(err)
	}
	if result != sdk.Next || h.sender.count() != 0 {
		t.Fatalf("disabled origin replied: result=%v count=%d", result, h.sender.count())
	}
}
