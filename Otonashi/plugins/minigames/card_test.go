package minigames

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html/template"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestCardHeightModels(t *testing.T) {
	if cardFixedHeight() != 226 {
		t.Fatalf("cardFixedHeight = %d, want 226", cardFixedHeight())
	}
	if helpCardHeight() != 468 {
		t.Fatalf("helpCardHeight = %d, want 468", helpCardHeight())
	}
	typical := blackjackGame{
		Player: []card{bjCard("♥", "10"), bjCard("♦", "7")},
		Dealer: []card{bjCard("♣", "10"), bjCard("♥", "6")},
	}
	if got := blackjackHeight(typical); got != 608 {
		t.Fatalf("blackjackHeight(2/2) = %d, want 608", got)
	}
	big := blackjackGame{
		Player: []card{bjCard("♥", "2"), bjCard("♦", "2"), bjCard("♣", "3"), bjCard("♠", "4"), bjCard("♥", "5")},
		Dealer: []card{
			bjCard("♣", "2"), bjCard("♥", "2"), bjCard("♦", "2"), bjCard("♠", "2"), bjCard("♣", "3"),
			bjCard("♥", "3"), bjCard("♦", "3"), bjCard("♠", "3"), bjCard("♣", "4"), bjCard("♥", "4"),
		},
	}
	if got := blackjackHeight(big); got != 704 {
		t.Fatalf("blackjackHeight(10/5) = %d, want 704", got)
	}
	if bjHandRows(9) != 1 || bjHandRows(10) != 2 || bjHandRows(18) != 2 || bjHandRows(19) != 3 || bjHandRows(0) != 1 {
		t.Fatalf("bjHandRows mismatch: %d %d %d %d %d", bjHandRows(9), bjHandRows(10), bjHandRows(18), bjHandRows(19), bjHandRows(0))
	}
	if scStageChrome != 26 {
		t.Fatalf("scStageChrome = %d, want 26", scStageChrome)
	}
	wantSC := map[int]int{
		2: 500, 3: 568, 4: 620, 5: 654, 6: 676, 7: 706, 8: 708,
		9: 750, 10: 777, 11: 797, 12: 823, 13: 833, 14: 850, 15: 878, 16: 888,
	}
	for side, want := range wantSC {
		if got := seeColorCardHeight(side); got != want {
			t.Fatalf("seeColorCardHeight(%d) = %d, want %d", side, got, want)
		}
	}
	if scBoardCardHeight(0) != 340 || scBoardCardHeight(1) != 282 || scBoardCardHeight(10) != 840 || scBoardCardHeight(11) != 902 {
		t.Fatalf("scBoardCardHeight mismatch: %d %d %d %d", scBoardCardHeight(0), scBoardCardHeight(1), scBoardCardHeight(10), scBoardCardHeight(11))
	}
}

func TestHelpCardRenderOriginAndFallbacks(t *testing.T) {
	h := newMGHarness(t)
	original := enableSCBackground(h)
	h.doSend(mgUser, "#小游戏帮助")
	requests := h.renderer.snapshot()
	if len(requests) != 1 {
		t.Fatalf("help renders = %d", len(requests))
	}
	req := requests[0]
	if req.Options.Width != 760 || req.Options.Height != 468 || req.Options.DeviceScaleFactor != 2 ||
		req.Options.WaitUntil != sdk.WaitDocumentStable || req.Options.WaitSelector != "#ready" ||
		!req.Options.OmitBackground || req.Options.CaptureSelector != ".card" {
		t.Fatalf("help render options = %+v", req.Options)
	}
	if got := strings.Count(req.HTML, `<div class="row">`); got != 4 {
		t.Fatalf("help rows = %d, want 4", got)
	}
	for _, want := range []string{
		"MINIGAMES", "小游戏帮助", "#猜拳", "#练习记忆力", "#21点", "#多人21点", "#加入21点", "#开始21点", "#给我点颜色看看",
		"进行中直接发编号或 #块 N", "45–60 秒闲置结算", "#查看原图", "控制面可分别开关四种玩法", "图片卡片可关闭回退文本", `class="card has-hero"`, `id="ready"`,
	} {
		mgMustContain(t, req.HTML, want)
	}
	for _, banned := range []string{`style="`, "<script", "http://", "https://"} {
		if strings.Contains(req.HTML, banned) {
			t.Fatalf("help HTML contains %q", banned)
		}
	}
	if out := h.sender.last(); len(out.Message) != 1 || out.Message[0].Type != "image" {
		t.Fatalf("help reply = %+v", out.Message)
	}
	// Quoted origin from another member returns the original backdrop.
	messageID := h.sender.lastMessageID()
	h.sender.clear()
	result, err := h.dispatch(h.quoteContext(messageID, mgUser+1, mgGroup, "#查看原图"))
	mgMustStop(t, result, err)
	if got := mgOutgoingImage(t, h.sender.last()); !bytes.Equal(got, original) {
		t.Fatal("help origin bytes mismatch")
	}

	// Fallbacks return the exact text help.
	cases := []struct {
		name string
		set  func(h *mgHarness, ctx *sdk.Context)
	}{
		{"use_picture_false", func(h *mgHarness, _ *sdk.Context) { mgSetBool(h.cfg, "use_picture", false) }},
		{"nil_renderer", func(_ *mgHarness, ctx *sdk.Context) { ctx.Render = nil }},
		{"render_error", func(h *mgHarness, _ *sdk.Context) {
			h.renderer.outcome = func(sdk.RenderRequest) sdk.RenderOutcome {
				return sdk.RenderOutcome{Text: "offline"}
			}
		}},
		{"compress_failure", func(h *mgHarness, _ *sdk.Context) {
			garbage := append([]byte("not-png"), bytes.Repeat([]byte{0xAB}, pluginkit.MaxCardBytes+16)...)
			h.renderer.outcome = func(sdk.RenderRequest) sdk.RenderOutcome {
				return sdk.RenderOutcome{Image: &sdk.RenderImage{Data: garbage}}
			}
		}},
		{"template_error", func(h *mgHarness, _ *sdk.Context) {
			saved := cardTemplates["help"]
			cardTemplates["help"] = nil
			h.t.Cleanup(func() { cardTemplates["help"] = saved })
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newMGHarness(t)
			ctx := env.context(mgUser, mgGroup, "#小游戏帮助")
			tc.set(env, ctx)
			result, err := env.dispatch(ctx)
			mgMustStop(t, result, err)
			if got := mgOutgoingText(env.sender.last()); got != help {
				t.Fatalf("%s fallback = %q", tc.name, got)
			}
			if len(env.sender.last().Message) != 1 || env.sender.last().Message[0].Type != "text" {
				t.Fatalf("%s fallback is not plain text", tc.name)
			}
		})
	}

	t.Run("large_png_compresses_to_jpeg", func(t *testing.T) {
		env := newMGHarness(t)
		large := mgNoisyPNG(320, 320)
		if len(large) <= pluginkit.MaxCardBytes {
			t.Fatalf("fixture png = %d bytes", len(large))
		}
		env.renderer.data = large
		env.doSend(mgUser, "#小游戏帮助")
		decoded, format := mgOutgoingImageFormat(t, env.sender.last())
		if format != "jpeg" || len(decoded) > pluginkit.MaxCardBytes {
			t.Fatalf("compressed format=%s size=%d", format, len(decoded))
		}
	})
}

func TestBlackjackCardRenderFallbackOriginAndBackground(t *testing.T) {
	h := newMGHarness(t)
	original := enableSCBackground(h)
	h.doSend(mgUser, "#21点")
	game := readBJGame(t, h, "g:7001", mgUser)
	requests := h.renderer.snapshot()
	if len(requests) != 1 {
		t.Fatalf("blackjack renders = %d", len(requests))
	}
	req := requests[0]
	if req.Options.Width != 760 || req.Options.Height != blackjackHeight(game) || req.Options.DeviceScaleFactor != 2 ||
		req.Options.WaitSelector != "#ready" || !req.Options.OmitBackground || req.Options.CaptureSelector != ".card" {
		t.Fatalf("blackjack options = %+v", req.Options)
	}
	for _, want := range []string{
		"BLACKJACK 21", "21点", "庄家 DEALER", "你 PLAYER", `class="pcard back"`, `class="pcard face`,
		"轮到你了", "#叫牌", "#停牌", `class="card has-hero"`, `id="ready"`,
	} {
		mgMustContain(t, req.HTML, want)
	}
	if got := strings.Count(req.HTML, `class="pcard face`); got != 3 {
		t.Fatalf("playing face cards = %d, want 3 (2 player + 1 dealer)", got)
	}
	if got := strings.Count(req.HTML, `class="pcard back"`); got != 1 {
		t.Fatalf("playing back cards = %d, want 1", got)
	}
	if strings.Contains(req.HTML, `style="`) || strings.Contains(req.HTML, "http://") || strings.Contains(req.HTML, "https://") {
		t.Fatal("blackjack card has inline style or external URL")
	}
	if out := h.sender.last(); len(out.Message) != 1 || out.Message[0].Type != "image" {
		t.Fatalf("blackjack reply = %+v", out.Message)
	}
	messageID := h.sender.lastMessageID()
	h.sender.clear()
	result, err := h.dispatch(h.quoteContext(messageID, mgUser, mgGroup, "#查看原图"))
	mgMustStop(t, result, err)
	if got := mgOutgoingImage(t, h.sender.last()); !bytes.Equal(got, original) {
		t.Fatal("blackjack origin bytes mismatch")
	}

	// A settled card flips the dealer hole card and shows the result badge.
	settleEnv := newMGHarness(t)
	enableSCBackground(settleEnv)
	mgSetBool(settleEnv.cfg, "use_picture", true)
	seedBJGame(t, settleEnv, "g:7001", mgUser, blackjackGame{
		Player: []card{bjCard("♥", "10"), bjCard("♦", "10")},
		Dealer: []card{bjCard("♣", "10"), bjCard("♥", "7")},
		Deck:   []card{bjCard("♠", "2")},
	})
	settleEnv.doSend(mgUser, "#停牌")
	settleGame := readBJGame(t, settleEnv, "g:7001", mgUser)
	if settleGame.State != "finished" || settleGame.Result != "player_win" {
		t.Fatalf("settled game = %+v", settleGame)
	}
	settleReq := settleEnv.renderer.snapshot()[0]
	if settleReq.Options.Height != blackjackHeight(settleGame) {
		t.Fatalf("settled height = %d, want %d", settleReq.Options.Height, blackjackHeight(settleGame))
	}
	mgMustContain(t, settleReq.HTML, "玩家胜")
	mgMustContain(t, settleReq.HTML, "玩家胜：你 20 点，庄家 17 点。")
	mgMustContain(t, settleReq.HTML, "#21点战绩")
	if strings.Contains(settleReq.HTML, `class="pcard back"`) {
		t.Fatal("settled card still hides dealer card")
	}
	if got := strings.Count(settleReq.HTML, `class="pcard face`); got != 4 {
		t.Fatalf("settled face cards = %d, want 4", got)
	}
	if got := settleEnv.renderer.snapshot()[0].Options.Height; got == 0 {
		t.Fatal("unreachable")
	}

	// Text fallback when use_picture=false matches blackjackText core fields.
	textEnv := newMGHarness(t)
	mgSetBool(textEnv.cfg, "use_picture", false)
	seedBJGame(t, textEnv, "g:7001", mgUser, blackjackGame{
		Player: []card{bjCard("♥", "10"), bjCard("♦", "10")},
		Dealer: []card{bjCard("♣", "10"), bjCard("♥", "7")},
		Deck:   []card{bjCard("♠", "2")},
	})
	textEnv.doSend(mgUser, "#停牌")
	text := mgOutgoingText(textEnv.sender.last())
	for _, want := range []string{"【21点 · 玩家胜】", "庄家：♣10 + ♥7 = 17点", "你：♥10 + ♦10 = 20点", "#21点 再来一局"} {
		mgMustContain(t, text, want)
	}
	if len(textEnv.renderer.snapshot()) != 0 {
		t.Fatal("use_picture=false called renderer")
	}

	// Private chat cards and private origin receipts work too.
	privEnv := newMGHarness(t)
	privOriginal := enableSCBackground(privEnv)
	privEnv.doSendPrivate(mgUser, "#21点")
	if privEnv.sender.last().MessageType != "private" || privEnv.sender.last().UserID != mgUser {
		t.Fatalf("private blackjack out = %+v", privEnv.sender.last())
	}
	privID := privEnv.sender.lastMessageID()
	privEnv.sender.clear()
	result, err = privEnv.dispatch(privEnv.quoteContext(privID, mgUser, 0, "#查看原图"))
	mgMustStop(t, result, err)
	if got := mgOutgoingImage(t, privEnv.sender.last()); !bytes.Equal(got, privOriginal) {
		t.Fatal("private blackjack origin mismatch")
	}
}

func TestCardBackgroundInvalidDroppedAndEscaping(t *testing.T) {
	t.Run("invalid_background_dropped", func(t *testing.T) {
		h := newMGHarness(t)
		h.bgEnabled = true
		original := mgPNG()
		h.bg = BackgroundImage{URI: `data:image/png;base64,AAAA");}body{`, Original: original, OriginalMIME: "image/png"}
		h.doSend(mgUser, "#21点")
		html := h.renderer.snapshot()[0].HTML
		if strings.Contains(html, `class="card has-hero"`) || strings.Contains(html, `AAAA")`) {
			t.Fatal("invalid background leaked into blackjack card")
		}
		sum := sha256.Sum256(original)
		if _, err := loadRaw(context.Background(), h.store, pluginkit.OriginImageKey(hex.EncodeToString(sum[:]))); err != nil {
			t.Fatal(err)
		}
		raw, _ := loadRaw(context.Background(), h.store, pluginkit.OriginImageKey(hex.EncodeToString(sum[:])))
		if raw != nil {
			t.Fatal("invalid background stored original bytes")
		}
	})

	t.Run("board_names_escaped", func(t *testing.T) {
		if cardTemplateErr != nil {
			t.Fatal(cardTemplateErr)
		}
		board := scBoard{
			910001: {Best: 30, Total: 40, Name: `<script>alert(1)</script>`},
			910002: {Best: 20, Total: 20, Name: `"><img src=x onerror=alert(1)>`},
		}
		view := buildSeeColorBoardView(board, 910001)
		chrome := view.chrome()
		chrome.Style = template.CSS(cardStyle)
		chrome.BackgroundURI = `data:image/png;base64,AAAA");}body{background:url(http://evil)`
		page, err := cardTemplates["sc_board"].Render(view)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(page, "<script>") || strings.Contains(page, "<img") {
			t.Fatal("unescaped HTML leaked into board card")
		}
		if !strings.Contains(page, "&lt;script&gt;") || !strings.Contains(page, "&lt;img src=x") {
			t.Fatal("escaped board names missing")
		}
		if strings.Contains(page, `style="`) {
			t.Fatal("inline style attribute present")
		}
		for _, banned := range []string{"http://", "https://", "evil", "background-image: url(", `class="card has-hero"`} {
			if strings.Contains(page, banned) {
				t.Fatalf("malicious background leaked %q", banned)
			}
		}
		valid := buildSeeColorBoardView(board, 910001)
		validChrome := valid.chrome()
		validChrome.Style = template.CSS(cardStyle)
		validChrome.BackgroundURI = "data:image/png;base64,AAAA"
		page, err = cardTemplates["sc_board"].Render(valid)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(page, `class="card has-hero"`) || !strings.Contains(page, `background-image: url("data:image/png;base64,AAAA")`) {
			t.Fatal("valid hero data URI missing")
		}
	})

	t.Run("seecolor_grid_css_uint8_only", func(t *testing.T) {
		view := buildSeeColorCardView(seecolorGame{
			Level: 2, Side: 3, Target: 4,
			Base: [3]uint8{10, 20, 30}, Diff: [3]uint8{11, 20, 30},
		})
		css := string(view.GridCSS())
		if css != ".tile-base { background-color: rgb(10, 20, 30); } .tile-diff { background-color: rgb(11, 20, 30); }" {
			t.Fatalf("GridCSS = %q", css)
		}
		page, err := cardTemplates["seecolor"].Render(func() *seecolorCardView {
			chrome := view.chrome()
			chrome.Style = template.CSS(cardStyle)
			return view
		}())
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(page, `style="`) || strings.Contains(page, "http://") || strings.Contains(page, "https://") {
			t.Fatal("seecolor template has inline style or network URL")
		}
		if got := strings.Count(page, `<div class="tile `); got != 9 {
			t.Fatalf("grid-3 tiles = %d, want 9", got)
		}
		if got := strings.Count(page, `class="color-stage"`); got != 1 {
			t.Fatalf("stage wrappers = %d, want 1", got)
		}
	})

	t.Run("seecolor_grid16_stage_and_escaping", func(t *testing.T) {
		if cardTemplateErr != nil || cardTemplates["seecolor"] == nil {
			t.Fatalf("seecolor template: %v", cardTemplateErr)
		}
		view := buildSeeColorCardView(seecolorGame{
			Level: 15, Side: 16, Target: 255,
			Base: [3]uint8{96, 128, 112}, Diff: [3]uint8{110, 142, 119},
			Scores: map[int64]int{mgUser: 512},
		})
		chrome := view.chrome()
		chrome.Style = template.CSS(cardStyle)
		chrome.BackgroundURI = `data:image/png;base64,AAAA");}body{background:url(http://evil)`
		page, err := cardTemplates["seecolor"].Render(view)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(page, `style="`) || strings.Contains(page, "<script") {
			t.Fatal("grid-16 card contains inline style or script")
		}
		for _, banned := range []string{"http://", "https://", "evil", "background-image: url(", `class="card has-hero"`} {
			if strings.Contains(page, banned) {
				t.Fatalf("malicious background leaked %q", banned)
			}
		}
		for _, want := range []string{
			`class="color-stage"`, `class="color-grid grid-16"`, "第 15 关", "回复编号或 #块", "本局累计 512 分",
			`<span class="tile-num">1</span>`, `<span class="tile-num">256</span>`, ".tile-base { background-color: rgb(96, 128, 112); }",
		} {
			if !strings.Contains(page, want) {
				t.Fatalf("grid-16 HTML missing %q", want)
			}
		}
		if got := strings.Count(page, `<div class="tile `); got != 256 {
			t.Fatalf("grid-16 tiles = %d, want 256", got)
		}
		if view.Height != 888 {
			t.Fatalf("grid-16 height = %d, want 888", view.Height)
		}
	})

	t.Run("seecolor_large_png_compresses", func(t *testing.T) {
		h := newMGHarness(t)
		large := mgNoisyPNG(320, 320)
		if len(large) <= pluginkit.MaxCardBytes {
			t.Fatalf("fixture png = %d", len(large))
		}
		h.renderer.data = large
		h.doSend(mgUser, "#给我点颜色看看")
		decoded, format := mgOutgoingImageFormat(t, h.sender.last())
		if format != "jpeg" || len(decoded) > pluginkit.MaxCardBytes {
			t.Fatalf("compressed format=%s size=%d", format, len(decoded))
		}
		if game := readSCGame(t, h, "g:7001"); game.State != "playing" {
			t.Fatalf("game = %+v", game)
		}
	})

	t.Run("board_and_result_fallbacks", func(t *testing.T) {
		h := newMGHarness(t)
		mgSetBool(h.cfg, "use_picture", false)
		enableSCBackground(h)
		// Board fallback text with empty board.
		h.doSend(mgUser, "#色榜")
		if got := mgOutgoingText(h.sender.last()); got != "本群还没有色榜记录，发送 #给我点颜色看看 开始挑战吧。" {
			t.Fatalf("board fallback = %q", got)
		}
		// Seecolor requires picture even when disabled.
		h.doSend(mgUser, "#给我点颜色看看")
		mgMustContain(t, mgOutgoingText(h.sender.last()), "需要开启图片卡片且渲染服务可用")

		// Mid-game use_picture=false end settles with result text fallback.
		mgSetBool(h.cfg, "use_picture", true)
		result, err := h.dispatch(h.contextFor(mgUser, mgGroup, "#给我点颜色看看", "阿甲", ""))
		mgMustStop(t, result, err)
		game := readSCGame(t, h, "g:7001")
		result, err = h.dispatch(h.contextFor(mgUser, mgGroup, fmt.Sprintf("#块 %d", game.Target+1), "阿甲", ""))
		mgMustStop(t, result, err)
		mgSetBool(h.cfg, "use_picture", false)
		h.doSend(mgUser, "#结束找色")
		text := mgOutgoingText(h.sender.last())
		for _, want := range []string{"【找色差 · 本局结算】", "共通过 1 关", "本局最高 4 分", "阿甲"} {
			mgMustContain(t, text, want)
		}
	})
}
