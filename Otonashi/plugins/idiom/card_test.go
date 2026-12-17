package idiom

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestCardHeightConstants(t *testing.T) {
	if got := roundCardHeight(); got != 518 {
		t.Fatalf("round card height = %d, want 518", got)
	}
	if got := rankListHeight(0); got != 56 {
		t.Fatalf("empty rank list height = %d, want 56", got)
	}
	if got := rankListHeight(1); got != 44 {
		t.Fatalf("single rank list height = %d, want 44", got)
	}
	if got := rankListHeight(10); got != 512 {
		t.Fatalf("ten rank list height = %d, want 512", got)
	}
	if got := listCardHeight(0); got != 328 {
		t.Fatalf("empty list card height = %d, want 328", got)
	}
	if got := listCardHeight(1); got != 316 {
		t.Fatalf("single list card height = %d, want 316", got)
	}
	if got := listCardHeight(2); got != 368 {
		t.Fatalf("two-row list card height = %d, want 368", got)
	}
	if got := listCardHeight(10); got != 784 {
		t.Fatalf("ten-row list card height = %d, want 784", got)
	}
}

func TestTemplateStaticRules(t *testing.T) {
	if cardTemplateErr != nil || cardTemplate == nil {
		t.Fatalf("template load error: %v", cardTemplateErr)
	}
	for _, banned := range []string{"<script", `style="`, "http://", "https://", "@import", "url(", "<img", ".ttf", ".woff", ".otf", "cdn."} {
		if strings.Contains(cardHTML, banned) {
			t.Fatalf("card template contains banned %q", banned)
		}
	}
	for _, want := range []string{
		"760px", "28px", "opacity:.085", `id="ready"`, "IDIOM STREAK",
		`viewBox="0 0 160 8"`, `{{.FooterLeft}}`, `{{.FooterRight}}`, `{{.Clue}}`,
	} {
		if !strings.Contains(cardHTML, want) {
			t.Fatalf("card template missing %q", want)
		}
	}
}

func TestRoundCardRenderingAndOptions(t *testing.T) {
	env := newTestEnv(t)
	cfg := env.config(map[string]any{"use_picture": true})
	if _, err := env.play("#猜成语", cfg, testGroup, 3001); err != nil {
		t.Fatal(err)
	}
	requests := env.renderer.snapshot()
	if len(requests) != 1 {
		t.Fatalf("render requests = %d, want 1", len(requests))
	}
	request := requests[0]
	if request.Options.Width != 760 || request.Options.Height != 518 || request.Options.DeviceScaleFactor != 2 ||
		request.Options.WaitUntil != sdk.WaitDocumentStable || request.Options.WaitSelector != "#ready" ||
		!request.Options.OmitBackground || request.Options.CaptureSelector != ".card" {
		t.Fatalf("render options = %+v", request.Options)
	}
	html := request.HTML
	for _, want := range []string{
		"IDIOM STREAK", "表情猜成语", puzzles[0].clue, "第 1 轮", "剩余 60 秒",
		"你的得分 0 · 本局答对 0 题", "提示：" + puzzles[0].hint,
		"OTONASHI · 音无", "IDIOM STREAK · 猜成语", `id="ready"`, `class="clue-card"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("round card missing %q", want)
		}
	}
	for _, banned := range []string{"<script", `style="`, "http://", "https://", "<img", "url("} {
		if strings.Contains(html, banned) {
			t.Fatalf("round card contains banned %q", banned)
		}
	}
	last := env.sender.last()
	if len(last.Message) != 1 || last.Message[0].Type != "image" {
		t.Fatalf("reply = %+v", last)
	}
	decoded, format, err := decodeCard(last.Message[0])
	if err != nil || format != "png" || !bytes.Equal(decoded, testPNG(t)) {
		t.Fatalf("card payload format=%s err=%v", format, err)
	}

	// The correct-answer transition renders a new-round card with a notice.
	env.renderer.reset()
	env.sender.reset()
	if _, err := env.direct(puzzles[0].answer, cfg, testGroup, 3002); err != nil {
		t.Fatal(err)
	}
	requests = env.renderer.snapshot()
	if len(requests) != 1 || requests[0].Options.Height != 518 {
		t.Fatalf("correct card requests = %d options=%+v", len(requests), requests[0].Options)
	}
	html = requests[0].HTML
	for _, want := range []string{"答对啦！「画蛇添足」&#43;1 分", puzzles[1].clue, "第 2 轮", "你的得分 1"} {
		if !strings.Contains(html, want) {
			t.Fatalf("correct card missing %q", want)
		}
	}
}

func TestSettlementAndBoardCardRendering(t *testing.T) {
	env := newTestEnv(t)
	cfg := env.config(map[string]any{"use_picture": true})
	if _, err := env.play("#猜成语", cfg, testGroup, 3001); err != nil {
		t.Fatal(err)
	}
	if _, err := env.direct(puzzles[0].answer, cfg, testGroup, 3002); err != nil {
		t.Fatal(err)
	}
	env.now = env.now.Add(12 * time.Second)
	if _, err := env.direct(puzzles[1].answer, cfg, testGroup, 3003); err != nil {
		t.Fatal(err)
	}
	env.renderer.reset()
	if _, err := env.play("#结束猜成语", cfg, testGroup, 3001); err != nil {
		t.Fatal(err)
	}
	requests := env.renderer.snapshot()
	if len(requests) != 1 || requests[0].Options.Height != listCardHeight(2) {
		t.Fatalf("settlement render = %d options=%+v", len(requests), requests[0])
	}
	html := requests[0].HTML
	for _, want := range []string{
		"本局战绩结算", "答对 2 题", "参与 2 人", `class="rank-row"`,
		"用户3002", "用户3003", "1 次", `class="rank-bar"`, `width="160"`,
		"OTONASHI · 音无", `id="ready"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("settlement card missing %q", want)
		}
	}
	if count := strings.Count(html, `class="rank-row"`); count != 2 {
		t.Fatalf("settlement rows = %d, want 2", count)
	}
	for _, banned := range []string{"<script", `style="`, "http://", "https://", "<img", "url("} {
		if strings.Contains(html, banned) {
			t.Fatalf("settlement card contains banned %q", banned)
		}
	}

	// Leaderboard card reuses the row layout and lists both players.
	env.renderer.reset()
	if _, err := env.play("#成语排行榜", cfg, testGroup, 3002); err != nil {
		t.Fatal(err)
	}
	requests = env.renderer.snapshot()
	if len(requests) != 1 || requests[0].Options.Height != listCardHeight(2) {
		t.Fatalf("board render = %d options=%+v", len(requests), requests[0])
	}
	html = requests[0].HTML
	for _, want := range []string{"成语排行榜", "本群累计答对次数 Top 10", "用户3002", "用户3003", "1 次", `class="rank-row"`} {
		if !strings.Contains(html, want) {
			t.Fatalf("board card missing %q", want)
		}
	}

	// Empty board uses the empty row and its compact height.
	env.renderer.reset()
	env2 := newTestEnv(t).withRandom(func() Random { return newScripted(0) })
	cfg2 := env2.config(map[string]any{"use_picture": true})
	if _, err := env2.play("#成语排行榜", cfg2, testGroup, 3001); err != nil {
		t.Fatal(err)
	}
	emptyRequests := env2.renderer.snapshot()
	if len(emptyRequests) != 1 || emptyRequests[0].Options.Height != listCardHeight(0) {
		t.Fatalf("empty board render = %d options=%+v", len(emptyRequests), emptyRequests[0])
	}
	mustContain(t, emptyRequests[0].HTML, "成语排行榜", "暂无记录，发送 #猜成语 开启第一局吧", "rank-row--empty")
}

func TestCardTemplateEscaping(t *testing.T) {
	if cardTemplate == nil {
		t.Fatal("card template unavailable")
	}
	malicious := `<script>alert("x")</script>`
	view := cardView{
		Mode: "round", Height: roundCardHeight(),
		Title: malicious, Subtitle: `<b>sub</b>`, Notice: `<img src=x onerror=alert(1)>`,
		Clue: "🐍", RoundLabel: "第 1 轮", RemainingLabel: "剩余 60 秒", ScoreLabel: "得分 0",
		Hint: "提示：<svg onload=alert(2)>", FooterLeft: cardFooterLeft, FooterRight: cardFooterRight,
	}
	page, err := cardTemplate.Render(view)
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{malicious, "<b>sub</b>", "<img src=x", "<svg onload="} {
		if strings.Contains(page, banned) {
			t.Fatalf("round template failed to escape %q", banned)
		}
	}
	for _, want := range []string{
		`&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt;`,
		`&lt;b&gt;sub&lt;/b&gt;`, `&lt;img src=x onerror=alert(1)&gt;`, `&lt;svg onload=alert(2)&gt;`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("round template missing escaped %q", want)
		}
	}
	if strings.Contains(page, `style="`) || strings.Contains(page, "<script") {
		t.Fatal("round template contains inline style or script")
	}

	listView := cardView{
		Mode: "settle", ModeLabel: "结算", Height: listCardHeight(1),
		Title: "结算", Subtitle: "sub", Notice: malicious,
		Rows:      []rankRowView{{Rank: 1, Name: malicious, Score: "<b>1</b>", Bar: 40}},
		EmptyText: "empty", FooterLeft: cardFooterLeft, FooterRight: cardFooterRight,
	}
	page, err = cardTemplate.Render(listView)
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{malicious, "<b>1</b>", "<script", `style="`} {
		if strings.Contains(page, banned) {
			t.Fatalf("list template failed to escape %q", banned)
		}
	}
	for _, want := range []string{
		`&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt;`, `&lt;b&gt;1&lt;/b&gt;`, `width="40"`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("list template missing escaped %q", want)
		}
	}
}

func TestCardRenderFallbackBranches(t *testing.T) {
	t.Run("renderer failure falls back to text", func(t *testing.T) {
		env := newTestEnv(t)
		cfg := env.config(map[string]any{"use_picture": true})
		env.renderer.outcome = func(sdk.RenderRequest) sdk.RenderOutcome {
			return sdk.RenderOutcome{Err: errors.New("render timeout")}
		}
		if _, err := env.play("#猜成语", cfg, testGroup, 3001); err != nil {
			t.Fatal(err)
		}
		if len(env.renderer.snapshot()) != 1 {
			t.Fatal("renderer was not attempted")
		}
		mustContain(t, env.sender.lastText(), "【表情猜成语】", puzzles[0].clue, "第 1 轮", "剩余 60 秒", "提示："+puzzles[0].hint)
		if last := env.sender.last(); len(last.Message) != 1 || last.Message[0].Type != "text" {
			t.Fatalf("fallback reply = %+v", last)
		}
	})

	t.Run("oversize corrupt render bytes fallback", func(t *testing.T) {
		env := newTestEnv(t)
		cfg := env.config(map[string]any{"use_picture": true})
		env.renderer.data = bytes.Repeat([]byte{0x01}, pluginkit.MaxCardBytes+128)
		if _, err := env.play("#猜成语", cfg, testGroup, 3001); err != nil {
			t.Fatal(err)
		}
		if last := env.sender.last(); len(last.Message) != 1 || last.Message[0].Type != "text" {
			t.Fatalf("render fallback = %+v", last)
		}
		mustContain(t, env.sender.lastText(), "【表情猜成语】")
	})

	t.Run("use_picture false skips render", func(t *testing.T) {
		env := newTestEnv(t)
		cfg := env.config(map[string]any{"use_picture": false})
		if _, err := env.play("#猜成语", cfg, testGroup, 3001); err != nil {
			t.Fatal(err)
		}
		if len(env.renderer.snapshot()) != 0 {
			t.Fatal("use_picture=false still rendered")
		}
		mustContain(t, env.sender.lastText(), "【表情猜成语】", puzzles[0].clue)
	})

	t.Run("nil renderer falls back", func(t *testing.T) {
		env := newTestEnv(t)
		cfg := env.config(map[string]any{"use_picture": true})
		ctx := env.contextFor("#猜成语", cfg, testGroup, 3001)
		ctx.Render = nil
		if _, err := env.call("idiom.play", ctx); err != nil {
			t.Fatal(err)
		}
		mustContain(t, env.sender.lastText(), "【表情猜成语】")
		if len(env.renderer.snapshot()) != 0 {
			t.Fatal("nil renderer reached fake renderer")
		}
	})

	t.Run("leaderboard and settlement render failures fall back", func(t *testing.T) {
		env := newTestEnv(t)
		cfg := env.config(map[string]any{"use_picture": true})
		env.renderer.outcome = func(sdk.RenderRequest) sdk.RenderOutcome {
			return sdk.RenderOutcome{}
		}
		if _, err := env.play("#成语排行榜", cfg, testGroup, 3001); err != nil {
			t.Fatal(err)
		}
		mustContain(t, env.sender.lastText(), "【成语排行榜】", "暂无记录")
		if _, err := env.play("#猜成语", cfg, testGroup, 3001); err != nil {
			t.Fatal(err)
		}
		if _, err := env.direct(puzzles[0].answer, cfg, testGroup, 3002); err != nil {
			t.Fatal(err)
		}
		if _, err := env.play("#结束猜成语", cfg, testGroup, 3001); err != nil {
			t.Fatal(err)
		}
		mustContain(t, env.sender.lastText(), "【本局战绩结算】", "答对 1 题", "1. 用户3002 · 1 次")
	})
}
