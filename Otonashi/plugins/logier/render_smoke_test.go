package logier_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	renderclient "github.com/nianyuechan/otonashi/Otonashi/internal/render"
	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

type logierRenderSmokeCase struct {
	Name    string               `json:"name"`
	Request renderclient.Request `json:"request"`
}

func TestSignLongQuoteUsesCompactLayout(t *testing.T) {
	longQuote := strings.Repeat("长寄语需要自然换行，并且不能挤掉底部信息。", 8)
	renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager, _ := newSignManager(t, &captureSender{}, logier.SignOptions{
		Now:      func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) },
		RandIntn: fixedGain(3),
		Quote:    fixedQuote{text: longQuote},
	}, nil, renderer, true)
	if err := manager.HandleEvent(context.Background(), signGroupEvent(22, "#签到")); err != nil {
		t.Fatal(err)
	}
	request := renderer.last()
	if got := fortuneDivText(request.HTML, "quote quote-long"); got != longQuote {
		t.Fatalf("compact quote text = %q, want the complete provider quote", got)
	}
	if request.Options.WaitSelector != "#ready" || !strings.Contains(request.HTML, `id="ready"`) {
		t.Fatalf("sign wait selector %q has no ready node", request.Options.WaitSelector)
	}
}

// TestCaptureLogierRenderRequests exports the exact requests produced by the
// real plugin handlers. TestChromedpSmoke in go-render consumes this file with
// a real Edge process; no browser or real QQ account is involved in this step.
func TestCaptureLogierRenderRequests(t *testing.T) {
	output := os.Getenv("LOGIER_RENDER_SMOKE_REQUESTS")
	if output == "" {
		t.Skip("set LOGIER_RENDER_SMOKE_REQUESTS to export real plugin render requests")
	}
	fixedNow := func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) }
	cases := make([]logierRenderSmokeCase, 0, 20)
	appendCase := func(name string, request sdk.RenderRequest) {
		t.Helper()
		if strings.TrimSpace(request.HTML) == "" {
			t.Fatalf("%s produced empty HTML", name)
		}
		if request.Options.WaitSelector != "" && (request.Options.WaitSelector != "#ready" || !strings.Contains(request.HTML, `id="ready"`)) {
			t.Fatalf("%s wait selector %q has no matching ready node", name, request.Options.WaitSelector)
		}
		if strings.Contains(request.HTML, "http://") || strings.Contains(request.HTML, "https://") {
			t.Fatalf("%s HTML contains a public-network resource", name)
		}
		cases = append(cases, logierRenderSmokeCase{
			Name: name,
			Request: renderclient.Request{
				HTML: request.HTML,
				Options: renderclient.RenderOptions{
					Width:             request.Options.Width,
					Height:            request.Options.Height,
					DeviceScaleFactor: request.Options.DeviceScaleFactor,
					TimeoutMS:         int(request.Options.Timeout / time.Millisecond),
					WaitUntil:         request.Options.WaitUntil,
					WaitSelector:      request.Options.WaitSelector,
				},
			},
		})
	}

	// Ordinary nickname and fortune card.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager, _ := newFortuneManager(t, &captureSender{}, logier.FortuneOptions{
			Now: fixedNow, Rand: func(int) int { return 0 },
		}, nil, renderer, true)
		if err := manager.HandleEvent(context.Background(), fortuneGroupEvent(20, "#今日运势")); err != nil {
			t.Fatal(err)
		}
		appendCase("fortune-normal", renderer.last())
	}

	// A long nickname must wrap without pushing the footer out of the 700 CSS px
	// viewport. Both nickname fields are set because the plugin prefers group card.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager, _ := newFortuneManager(t, &captureSender{}, logier.FortuneOptions{
			Now: fixedNow, Rand: func(int) int { return 0 },
		}, nil, renderer, true)
		event := fortuneGroupEvent(21, "#今日运势")
		longNickname := strings.Repeat("超长昵称", 12)
		event.Sender.Nickname = longNickname
		event.Sender.Card = longNickname
		if err := manager.HandleEvent(context.Background(), event); err != nil {
			t.Fatal(err)
		}
		appendCase("fortune-long-nickname", renderer.last())
	}

	// The second request is a repeat check-in and must keep the same gain/day.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager, _ := newSignManager(t, &captureSender{}, logier.SignOptions{
			Now: fixedNow, RandIntn: fixedGain(3), Quote: fixedQuote{text: "固定寄语"},
		}, nil, renderer, true)
		if err := manager.HandleEvent(context.Background(), signGroupEvent(20, "#签到")); err != nil {
			t.Fatal(err)
		}
		if err := manager.HandleEvent(context.Background(), signGroupEvent(20, "#签到")); err != nil {
			t.Fatal(err)
		}
		request := renderer.last()
		if got := signDivText(request.HTML, "sign-line"); got != "今日已签到，今日已获得 +4 好感" {
			t.Fatalf("repeat sign line = %q", got)
		}
		appendCase("sign-repeat", request)
	}

	// A long provider quote exercises wrapping, footer visibility and overflow.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		longQuote := strings.Repeat("长寄语需要自然换行，并且不能挤掉底部信息。", 8)
		manager, _ := newSignManager(t, &captureSender{}, logier.SignOptions{
			Now: fixedNow, RandIntn: fixedGain(3), Quote: fixedQuote{text: longQuote},
		}, nil, renderer, true)
		if err := manager.HandleEvent(context.Background(), signGroupEvent(22, "#签到")); err != nil {
			t.Fatal(err)
		}
		request := renderer.last()
		if got := fortuneDivText(request.HTML, "quote quote-long"); got != longQuote {
			t.Fatalf("long quote was not preserved in the real plugin HTML")
		}
		appendCase("sign-long-quote", request)
	}

	// First daily wife draw: member name, identity, date and verse.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager := newMarryManager(t, &captureSender{}, logier.MarryOptions{
			Now: fixedNow, Rand: func(int) int { return 0 },
		}, nil, renderer, storage.NewMemory(), &fakeMarryQuerier{members: standardMarryMembers()})
		if err := manager.HandleEvent(context.Background(), marryGroupEvent(10, 100, 20, "#今日老婆")); err != nil {
			t.Fatal(err)
		}
		request := renderer.last()
		if got := fortuneDivText(request.HTML, "name"); got != "小满" {
			t.Fatalf("marry first name = %q", got)
		}
		if got := fortuneDivText(request.HTML, "identity"); got != "QQ：10001" {
			t.Fatalf("marry identity = %q", got)
		}
		appendCase("marry-first", request)
	}

	// The same day's repeat must keep the same member and show the reuse status.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager := newMarryManager(t, &captureSender{}, logier.MarryOptions{
			Now: fixedNow, Rand: func(int) int { return 0 },
		}, nil, renderer, storage.NewMemory(), &fakeMarryQuerier{members: standardMarryMembers()})
		event := marryGroupEvent(10, 100, 20, "#今日老婆")
		if err := manager.HandleEvent(context.Background(), event); err != nil {
			t.Fatal(err)
		}
		if err := manager.HandleEvent(context.Background(), event); err != nil {
			t.Fatal(err)
		}
		request := renderer.last()
		if got := fortuneDivText(request.HTML, "status"); got != "今天已经迎娶过了" {
			t.Fatalf("marry repeat status = %q", got)
		}
		if got := fortuneDivText(request.HTML, "name"); got != "小满" {
			t.Fatalf("marry repeat name = %q", got)
		}
		appendCase("marry-repeat", request)
	}

	// A long member name must use the compact name class and keep the footer.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		longName := strings.Repeat("超长新娘名", 10)
		manager := newMarryManager(t, &captureSender{}, logier.MarryOptions{
			Now: fixedNow, Rand: func(int) int { return 0 },
		}, nil, renderer, storage.NewMemory(), &fakeMarryQuerier{members: []sdk.GroupMemberInfo{
			{GroupID: 100, UserID: 10, Nickname: "机器人"},
			{GroupID: 100, UserID: 22, Nickname: "请求者", Card: "请求者名片"},
			{GroupID: 100, UserID: 10001, Nickname: longName, Card: longName},
		}})
		if err := manager.HandleEvent(context.Background(), marryGroupEvent(10, 100, 22, "#今日老婆")); err != nil {
			t.Fatal(err)
		}
		request := renderer.last()
		if got := fortuneDivText(request.HTML, "name name-xlong"); got != longName {
			t.Fatalf("long name class/text = %q", got)
		}
		if !strings.Contains(request.HTML, `id="ready"`) {
			t.Fatal("long-name card has no ready footer")
		}
		appendCase("marry-long-name", request)
	}

	// Ordinary first hexagram draw with a question.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager, _ := newSuanGuaManager(t, &captureSender{}, logier.SuanGuaOptions{
			Now: fixedNow, Rand: func(int) int { return 0 },
		}, nil, renderer, storage.NewMemory())
		if err := manager.HandleEvent(context.Background(), suanGuaGroupEvent(20, "#算一卦 明日面试")); err != nil {
			t.Fatal(err)
		}
		request := renderer.last()
		if got := suanGuaSpanText(request.HTML, "status"); got != "今日首卦" {
			t.Fatalf("suangua first status = %q", got)
		}
		if got := fortuneDivText(request.HTML, "guaname"); !strings.Contains(got, "乾为天") {
			t.Fatalf("suangua first hexagram = %q", got)
		}
		appendCase("suangua-first", request)
	}

	// A redraw consumes the daily budget; a second redraw shows the exhausted
	// state while keeping the redrawn hexagram.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		draws := 0
		manager, _ := newSuanGuaManager(t, &captureSender{}, logier.SuanGuaOptions{
			Now: fixedNow, Rand: func(int) int {
				draws++
				return draws - 1
			},
		}, nil, renderer, storage.NewMemory())
		for _, text := range []string{"#算一卦", "#悔卦", "#悔卦"} {
			if err := manager.HandleEvent(context.Background(), suanGuaGroupEvent(21, text)); err != nil {
				t.Fatal(err)
			}
		}
		request := renderer.last()
		if got := suanGuaSpanText(request.HTML, "status"); got != "今日已悔过卦，卦象保持不变" {
			t.Fatalf("suangua exhausted status = %q", got)
		}
		if got := fortuneDivText(request.HTML, "guaname"); !strings.Contains(got, "坤为地") {
			t.Fatalf("suangua exhausted hexagram = %q, want the redrawn 坤为地", got)
		}
		appendCase("suangua-exhausted", request)
	}

	// Worst case for the 560x900 viewport: a long nickname, the 120-rune
	// question cap, and the longest embedded description (坤为地, index 1).
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager, _ := newSuanGuaManager(t, &captureSender{}, logier.SuanGuaOptions{
			Now: fixedNow, Rand: func(int) int { return 1 },
		}, nil, renderer, storage.NewMemory())
		event := suanGuaGroupEvent(23, "#算一卦 "+strings.Repeat("长问题需要自然换行，并且不能挤出页脚。", 12))
		event.Sender.Nickname = strings.Repeat("超长昵称", 12)
		event.Sender.Card = event.Sender.Nickname
		if err := manager.HandleEvent(context.Background(), event); err != nil {
			t.Fatal(err)
		}
		request := renderer.last()
		if got := fortuneDivText(request.HTML, "question question-long"); got == "" {
			t.Fatalf("suangua long question class missing")
		}
		if got := fortuneDivText(request.HTML, "guaname"); !strings.Contains(got, "坤为地") {
			t.Fatalf("suangua longest hexagram = %q", got)
		}
		if !strings.Contains(request.HTML, `id="ready"`) {
			t.Fatalf("suangua worst-case card has no ready footer")
		}
		appendCase("suangua-long-all", request)
	}

	// First daily CP draw: both sanitized names, partner identity, date and the
	// new-pair status.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager := newCPManager(t, &captureSender{}, logier.CPMakerOptions{
			Now: fixedNow, Rand: func(int) int { return 0 },
		}, map[string]any{"enabled": true}, renderer, storage.NewMemory(), &fakeCPQuerier{members: standardCPMembers()})
		if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "#今日CP")); err != nil {
			t.Fatal(err)
		}
		request := renderer.last()
		if got := fortuneDivText(request.HTML, "label"); got != "今日配对结果" {
			t.Fatalf("cp first label = %q", got)
		}
		if got := fortuneDivText(request.HTML, "identity"); got != "对方 QQ：10001" {
			t.Fatalf("cp first identity = %q", got)
		}
		appendCase("cp-first", request)
	}

	// The same-day repeat must keep the same partner and show the reuse status
	// without another member query.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		querier := &fakeCPQuerier{members: standardCPMembers()}
		manager := newCPManager(t, &captureSender{}, logier.CPMakerOptions{
			Now: fixedNow, Rand: func(int) int { return 0 },
		}, map[string]any{"enabled": true}, renderer, storage.NewMemory(), querier)
		event := cpGroupEvent(10, 100, 20, "#今日CP")
		for i := 0; i < 2; i++ {
			if err := manager.HandleEvent(context.Background(), event); err != nil {
				t.Fatal(err)
			}
		}
		if querier.count() != 1 {
			t.Fatalf("cp repeat queried members %d times", querier.count())
		}
		request := renderer.last()
		if got := fortuneDivText(request.HTML, "status"); got != "今天已经配过了" {
			t.Fatalf("cp repeat status = %q", got)
		}
		if got := fortuneDivText(request.HTML, "identity"); got != "对方 QQ：10001" {
			t.Fatalf("cp repeat identity = %q", got)
		}
		appendCase("cp-repeat", request)
	}

	// A long requester and partner exercise the six-rune cap and the 168 px
	// name boxes without pushing the footer out of the 640 px card.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		querier := &fakeCPQuerier{members: []sdk.GroupMemberInfo{
			{GroupID: 100, UserID: 10, Nickname: "机器人"},
			{GroupID: 100, UserID: 20, Nickname: "请求者", Card: "请求者名片"},
			{GroupID: 100, UserID: 10001, Nickname: "对象昵称", Card: "超长对象昵称呀"},
		}}
		manager := newCPManager(t, &captureSender{}, logier.CPMakerOptions{
			Now: fixedNow, Rand: func(int) int { return 0 },
		}, map[string]any{"enabled": true}, renderer, storage.NewMemory(), querier)
		event := cpGroupEvent(10, 100, 20, "#今日CP")
		event.Sender.Card = "超长请求者昵称"
		if err := manager.HandleEvent(context.Background(), event); err != nil {
			t.Fatal(err)
		}
		request := renderer.last()
		if !strings.Contains(request.HTML, "超长请求者") || !strings.Contains(request.HTML, "超长对象昵") {
			t.Fatalf("cp long-name card did not keep the six-rune names: %s", request.HTML)
		}
		if !strings.Contains(request.HTML, `id="ready"`) {
			t.Fatalf("cp long-name card has no ready footer")
		}
		appendCase("cp-long-name", request)
	}

	// Single-card tarot: card 0 upright and card 1 reversed. These two cover
	// the offline single page with and without the reversed text.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager, _ := newTarotManager(t, &captureSender{}, nil, renderer, logier.TarotOptions{Rand: tarotSequenceRand(0, 0)})
		if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "#塔罗牌 今天")); err != nil {
			t.Fatal(err)
		}
		request := renderer.last()
		for _, want := range []string{"离线塔罗", "OFFLINE TAROT", "愚者", "The Fool", "正位", "牌义", "解读"} {
			if !strings.Contains(request.HTML, want) {
				t.Fatalf("tarot single-up HTML missing %q", want)
			}
		}
		appendCase("tarot-single-up", request)
	}
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager, _ := newTarotManager(t, &captureSender{}, nil, renderer, logier.TarotOptions{Rand: tarotSequenceRand(1, 1)})
		if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "#塔罗牌 今天")); err != nil {
			t.Fatal(err)
		}
		request := renderer.last()
		for _, want := range []string{"魔术师", "The Magician", "逆位", "牌义"} {
			if !strings.Contains(request.HTML, want) {
				t.Fatalf("tarot single-down HTML missing %q", want)
			}
		}
		appendCase("tarot-single-down", request)
	}

	// The tallest embedded description is card 13 reversed (死神, 15 estimated
	// rows) combined with the 60-rune question cap. This is the worst case for
	// the single-page height estimate.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager, _ := newTarotManager(t, &captureSender{}, nil, renderer, logier.TarotOptions{Rand: tarotSequenceRand(13, 1)})
		longQuestion := strings.Repeat("长问题需要自然换行并且不能挤掉底部信息。", 5)
		if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 23, "塔罗牌 "+longQuestion)); err != nil {
			t.Fatal(err)
		}
		request := renderer.last()
		for _, want := range []string{"死神", "Death", "逆位", "一样是旧有模式的解体", "…"} {
			if !strings.Contains(request.HTML, want) {
				t.Fatalf("tarot longest HTML missing %q", want)
			}
		}
		appendCase("tarot-long-all", request)
	}

	// Three-card draw: deterministic partial shuffle 0,1,2, three pages.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager, _ := newTarotManager(t, &captureSender{}, nil, renderer, logier.TarotOptions{Rand: tarotSequenceRand(0, 0, 0, 0, 0, 0)})
		if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "占卜 工作")); err != nil {
			t.Fatal(err)
		}
		requests := renderer.snapshot()
		if len(requests) != 3 {
			t.Fatalf("tarot three render requests = %d, want 3", len(requests))
		}
		for index, request := range requests {
			if !strings.Contains(request.HTML, "三牌占卜") ||
				!strings.Contains(request.HTML, fmt.Sprintf("THREE CARD · %d/3", index+1)) ||
				!strings.Contains(request.HTML, "本次抽取三张不同的牌") {
				t.Fatalf("tarot three page %d HTML lacks its mode/label/note", index+1)
			}
			appendCase(fmt.Sprintf("tarot-three-%d", index+1), request)
		}
	}

	// Rainbow major arcana: card 21 (世界), hue 344, dynamic inline CSS.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager, _ := newTarotManager(t, &captureSender{}, nil, renderer, logier.TarotOptions{Rand: tarotSequenceRand(21, 0)})
		if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 20, "#彩虹塔罗牌")); err != nil {
			t.Fatal(err)
		}
		request := renderer.last()
		for _, want := range []string{"彩虹塔罗", "RAINBOW · 0–21", "大阿尔卡那", "世界", "card rainbow", "--hue: 344"} {
			if !strings.Contains(request.HTML, want) {
				t.Fatalf("tarot rainbow HTML missing %q", want)
			}
		}
		appendCase("tarot-rainbow", request)
	}

	// Worst-case three-card draw: mixed orientations, the longest description
	// (card 13 reversed) with the 60-rune question cap on page one, and two more
	// distinct cards. Partial Fisher-Yates picks 13, 5, 40; orientations are
	// reversed, upright, reversed.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager, _ := newTarotManager(t, &captureSender{}, nil, renderer, logier.TarotOptions{Rand: tarotSequenceRand(13, 4, 38, 1, 0, 1)})
		longQuestion := strings.Repeat("长问题需要自然换行并且不能挤掉底部信息。", 5)
		if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 24, "占卜 "+longQuestion)); err != nil {
			t.Fatal(err)
		}
		requests := renderer.snapshot()
		if len(requests) != 3 {
			t.Fatalf("tarot mixed three render requests = %d, want 3", len(requests))
		}
		first := requests[0].HTML
		for _, want := range []string{"三牌占卜", "THREE CARD · 1/3", "死神", "Death", "逆位", "…", "问题摘要", "本次抽取三张不同的牌"} {
			if !strings.Contains(first, want) {
				t.Fatalf("tarot mixed page 1 HTML missing %q", want)
			}
		}
		if strings.Contains(first, "正位") {
			t.Fatalf("tarot mixed page 1 showed both orientations")
		}
		for index, want := range []string{"正位", "逆位"} {
			if !strings.Contains(requests[index+1].HTML, want) {
				t.Fatalf("tarot mixed page %d lacks %q", index+2, want)
			}
			if strings.Contains(requests[index+1].HTML, "问题摘要") {
				t.Fatalf("tarot mixed page %d repeated the question", index+2)
			}
		}
		ids := make(map[string]bool, 3)
		pattern := regexp.MustCompile(`watermark">(\d+)<`)
		for index, request := range requests {
			for _, want := range []string{"牌义", "解读", "本次抽取三张不同的牌"} {
				if !strings.Contains(request.HTML, want) {
					t.Fatalf("tarot mixed page %d lacks %q", index+1, want)
				}
			}
			match := pattern.FindStringSubmatch(request.HTML)
			if len(match) != 2 {
				t.Fatalf("tarot mixed page %d has no numeric watermark", index+1)
			}
			if ids[match[1]] {
				t.Fatalf("duplicate card id %s in the mixed three-card draw", match[1])
			}
			ids[match[1]] = true
		}
		for index, request := range requests {
			appendCase(fmt.Sprintf("tarot-three-mixed-%d", index+1), request)
		}
	}

	// Rainbow card 0 (愚者) covers the first hue step and the zero number the
	// eyebrow prints; card 21 (世界) keeps the other end of the arcana.
	{
		renderer := &fakePluginRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		manager, _ := newTarotManager(t, &captureSender{}, nil, renderer, logier.TarotOptions{Rand: tarotSequenceRand(0, 0)})
		if err := manager.HandleEvent(context.Background(), cpGroupEvent(10, 100, 25, "#彩虹塔罗牌 今天")); err != nil {
			t.Fatal(err)
		}
		request := renderer.last()
		for _, want := range []string{"彩虹塔罗", "RAINBOW · 0–21", "第 0 位", "大阿尔卡那 · 彩虹牌", "愚者", "The Fool", "正位", "card rainbow", "--hue: 8"} {
			if !strings.Contains(request.HTML, want) {
				t.Fatalf("tarot rainbow zero HTML missing %q", want)
			}
		}
		appendCase("tarot-rainbow-zero", request)
	}

	payload, err := json.MarshalIndent(cases, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, append(payload, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("captured %d real plugin render requests at %s", len(cases), output)
}
