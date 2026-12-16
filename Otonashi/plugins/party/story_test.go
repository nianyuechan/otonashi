package party

import (
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func setupStory(h *harness, users ...int64) {
	h.t.Helper()
	h.doSend(users[0], "#发起故事接龙")
	for _, user := range users[1:] {
		h.doSend(user, "#加入故事接龙")
	}
}

func TestStoryLobbyLimitsAndScopes(t *testing.T) {
	h := newHarness(t)
	for index := 0; index < 10; index++ {
		h.names[int64(10001+index)] = "玩家" + string(rune('甲'+index))
	}
	h.doSend(10001, "#发起故事接龙")
	mustContain(t, lastText(h.sender), "已创建故事接龙大厅，你是 1 号玩家")

	h.doSend(10001, "#开始故事接龙")
	mustContain(t, lastText(h.sender), "至少需要 2 位玩家才能开始，当前 1 人")
	h.doSend(10010, "#开始故事接龙")
	mustContain(t, lastText(h.sender), "只有已加入大厅的玩家可以开始")
	h.doSend(10001, "#加入故事接龙")
	mustContain(t, lastText(h.sender), "你已经在故事接龙大厅里啦")

	for user := int64(10002); user <= 10008; user++ {
		h.doSend(user, "#加入故事接龙")
		mustContain(t, lastText(h.sender), "你已加入故事接龙大厅")
	}
	game := h.decodeStory()
	if game.State != "lobby" || len(game.Players) != 8 {
		t.Fatalf("lobby = %+v", game)
	}
	h.doSend(10009, "#加入故事接龙")
	mustContain(t, lastText(h.sender), "故事接龙最多 8 位玩家，本局已满")

	for _, text := range []string{"#发起故事接龙", "#加入故事接龙", "#开始故事接龙", "#续写 一段测试正文", "#结束故事接龙"} {
		result, err := h.send(10010, 0, text)
		mustStop(t, result, err)
		mustContain(t, lastText(h.sender), "请到群里发送对应命令和大家一起游玩。")
	}
	h.doSend(10010, "#发起故事接龙")
	mustContain(t, lastText(h.sender), "正在主持故事接龙（等待加入，8 人）")

	h.sender.clear()
	h.doSend(10008, "#开始故事接龙")
	game = h.decodeStory()
	if game.State != "playing" || game.Turn != 0 || game.Round != 1 || game.MaxRounds != 2 {
		t.Fatalf("started story = %+v", game)
	}
	if len(game.Keywords) != 12 || game.Opening == "" || len(game.Segments) != 0 {
		t.Fatalf("started story content = %+v", game)
	}
	msg := lastText(h.sender)
	mustContain(t, msg, "@10001")
	mustContain(t, msg, "开篇："+game.Opening)
	mustContain(t, msg, "第 1 段关键词：「"+game.Keywords[0]+"」")
	mustContain(t, msg, "#续写")
}

func TestStoryFullAutomaticFinishAndCard(t *testing.T) {
	h := newHarness(t)
	h.names[10001] = "阿甲"
	h.names[10002] = "阿乙"
	h.p.storyKeywords = []string{"灯塔", "纸飞机", "星尘"}
	h.p.storyOpenings = []string{"测试开篇句子。"}
	renderer := h.installRenderer()
	setupStory(h, 10001, 10002)

	h.sender.clear()
	h.doSend(10001, "#开始故事接龙")
	game := h.decodeStory()
	if game.State != "playing" || game.Turn != 0 || game.Round != 1 || game.MaxRounds != 2 || len(game.Keywords) != 4 {
		t.Fatalf("started story = %+v", game)
	}
	if game.Opening != "测试开篇句子。" || game.Keywords[0] == "" {
		t.Fatalf("opening/keywords = %q %v", game.Opening, game.Keywords)
	}
	startMsg := lastText(h.sender)
	mustContain(t, startMsg, "开篇：测试开篇句子。")
	mustContain(t, startMsg, "第 1 段关键词：「"+game.Keywords[0]+"」")
	mustContain(t, startMsg, "@10001")

	// Invalid lengths and off-turn writes are rejected.
	h.doSend(10001, "#续写 太短")
	mustContain(t, lastText(h.sender), "续写正文需为 4–160 个字符")
	h.doSend(10001, "#续写 "+strings.Repeat("字", 161))
	mustContain(t, lastText(h.sender), "续写正文需为 4–160 个字符")
	h.doSend(10002, "#续写 乙先写一段正文")
	mustContain(t, lastText(h.sender), "现在轮到 阿甲 续写")
	if after := h.decodeStory(); len(after.Segments) != 0 || after.Epoch != game.Epoch {
		t.Fatalf("invalid writes mutated state: %+v", after)
	}

	// A writes segment 1: plain text confirmation only, no rendering.
	h.sender.clear()
	text1 := "灯塔下的小船缓缓驶出港口 Sunset and 星光 mixed together."
	h.doSend(10001, "#续写 "+text1)
	after1 := h.decodeStory()
	if after1.Turn != 1 || after1.Round != 1 || len(after1.Segments) != 1 {
		t.Fatalf("after write 1 = %+v", after1)
	}
	if after1.Segments[0].Text != text1 || after1.Segments[0].Keyword != game.Keywords[0] || after1.Segments[0].Author != 10001 || after1.Segments[0].Name != "阿甲" {
		t.Fatalf("segment 1 = %+v", after1.Segments[0])
	}
	msg := lastText(h.sender)
	mustContain(t, msg, "✅ 第 1 段已收录（关键词「"+game.Keywords[0]+"」· 作者 阿甲）")
	mustContain(t, msg, "下一段关键词：「"+game.Keywords[1]+"」")
	mustContain(t, msg, "@10002")
	mustContain(t, msg, "第 1 轮")
	if len(renderer.snapshot()) != 0 {
		t.Fatal("intermediate story write rendered a card")
	}

	// B uses the alias #讲述 for segment 2.
	h.doSend(10002, "#讲述 Wind pushed the纸飞机 across the quiet lake 轻轻飘远")
	after2 := h.decodeStory()
	if after2.Turn != 0 || after2.Round != 2 || len(after2.Segments) != 2 {
		t.Fatalf("after write 2 = %+v", after2)
	}
	mustContain(t, lastText(h.sender), "✅ 第 2 段已收录")
	mustContain(t, lastText(h.sender), "@10001")
	if after2.Segments[1].Keyword != game.Keywords[1] || after2.Segments[1].Author != 10002 {
		t.Fatalf("segment 2 = %+v", after2.Segments[1])
	}
	if len(renderer.snapshot()) != 0 {
		t.Fatal("intermediate story write rendered a card")
	}

	// A writes segment 3, then B writes the fourth and final segment.
	h.doSend(10001, "#续写 星尘落在甲板上，大家安静地听着海浪 Hello World 2026")
	after3 := h.decodeStory()
	if after3.Turn != 1 || after3.Round != 2 || len(after3.Segments) != 3 || after3.State != "playing" {
		t.Fatalf("after write 3 = %+v", after3)
	}
	if len(renderer.snapshot()) != 0 {
		t.Fatal("third write rendered a card")
	}
	h.sender.clear()
	text4 := "Finally the lighthouse beam found them 灯塔的光终于照到了小船。"
	h.doSend(10002, "#续写 "+text4)
	finished := h.decodeStory()
	if finished.State != "finished" || len(finished.Segments) != 4 {
		t.Fatalf("finished story = %+v", finished)
	}
	requests := renderer.snapshot()
	if len(requests) != 1 {
		t.Fatalf("story card render requests = %d, want 1", len(requests))
	}
	request := requests[0]
	view := buildStoryCardView(finished)
	if request.Options.Width != 760 || request.Options.Height != view.Height || request.Options.DeviceScaleFactor != 2 ||
		request.Options.WaitUntil != sdk.WaitDocumentStable || request.Options.WaitSelector != "#ready" ||
		!request.Options.OmitBackground || request.Options.CaptureSelector != ".card" {
		t.Fatalf("story card options = %+v, view height %d", request.Options, view.Height)
	}
	for _, want := range []string{"故事接龙 · 合集", "测试开篇句子。", text1, text4, "参演｜阿甲、阿乙", "关键词｜", `class="story-meta"`, `id="ready"`} {
		mustContain(t, request.HTML, want)
	}
	if count := strings.Count(request.HTML, `class="story-seg"`); count != 4 {
		t.Fatalf("rendered story segments = %d, want 4", count)
	}
	if strings.Contains(request.HTML, `style="`) || strings.Contains(request.HTML, "http://") || strings.Contains(request.HTML, "https://") {
		t.Fatal("story card contains inline style or external URL")
	}
	if h.sender.count() != 1 || h.sender.last().Message[0].Type != "image" {
		t.Fatalf("finished story reply = %+v", h.sender.snapshot())
	}
}

func TestStoryFallbackTextAndEarlyAbortPermissions(t *testing.T) {
	t.Run("fallback_text_when_picture_disabled", func(t *testing.T) {
		h := newHarness(t)
		h.names[10001] = "阿甲"
		h.names[10002] = "阿乙"
		h.p.storyKeywords = []string{"灯塔", "纸飞机"}
		h.p.storyOpenings = []string{"测试开篇句子。"}
		h.setConfigBool("use_picture", false)
		renderer := h.installRenderer()
		setupStory(h, 10001, 10002)
		h.doSend(10001, "#开始故事接龙")
		h.doSend(10001, "#续写 甲的第一段故事内容")
		h.doSend(10002, "#续写 乙的第二段故事内容")
		h.doSend(10001, "#续写 甲的第三段故事内容")
		h.doSend(10002, "#续写 乙的第四段故事内容")
		if len(renderer.snapshot()) != 0 {
			t.Fatal("use_picture=false still rendered a card")
		}
		text := lastText(h.sender)
		for _, want := range []string{"【故事接龙 · 合集】", "开篇：测试开篇句子。", "甲的第一段故事内容", "乙的第四段故事内容", "参演者：阿甲、阿乙", "关键词：「"} {
			mustContain(t, text, want)
		}
	})

	t.Run("lobby_and_empty_abort_and_privileges", func(t *testing.T) {
		privilegeCases := []struct {
			name  string
			perms sdk.Permissions
		}{
			{"admin", sdk.Permissions{IsAdmin: true}},
			{"owner", sdk.Permissions{IsOwner: true}},
			{"master", sdk.Permissions{IsMaster: true}},
		}
		for _, testCase := range privilegeCases {
			h := newHarness(t)
			h.names[10001] = "阿甲"
			h.names[10002] = "阿乙"
			h.names[10003] = "阿丙"
			h.p.storyKeywords = []string{"灯塔", "纸飞机", "星尘"}
			h.p.storyOpenings = []string{"测试开篇句子。"}
			setupStory(h, 10001, 10002)
			h.doSend(10001, "#开始故事接龙")
			h.doSend(10001, "#续写 只有一段的完整故事")
			h.doSend(10002, "#结束故事接龙")
			mustContain(t, lastText(h.sender), "只有发起者或管理员可以结束故事接龙。")
			if h.decodeStory().State != "playing" {
				t.Fatalf("%s: unauthorised abort changed state", testCase.name)
			}
			h.perms = testCase.perms
			h.sender.clear()
			h.doSend(10003, "#结束故事接龙")
			h.perms = sdk.Permissions{}
			if h.decodeStory().State != "finished" {
				t.Fatalf("%s: privileged abort did not settle game", testCase.name)
			}
			mustContain(t, lastText(h.sender), "【故事接龙 · 合集】")
			mustContain(t, lastText(h.sender), "只有一段的完整故事")
		}

		// Lobby abort cancels without a card.
		h := newHarness(t)
		h.doSend(10001, "#发起故事接龙")
		h.doSend(10001, "#结束故事接龙")
		mustContain(t, lastText(h.sender), "已取消故事接龙大厅。")
		if h.decodeStory().State != "finished" || h.decodeStory().RoundID == "" {
			t.Fatal("lobby abort did not finish")
		}
		// Playing with zero segments cancels without a collection card.
		h.doSend(10001, "#发起故事接龙")
		h.doSend(10002, "#加入故事接龙")
		h.doSend(10001, "#开始故事接龙")
		h.sender.clear()
		h.doSend(10001, "#结束故事接龙")
		mustContain(t, lastText(h.sender), "还没有人续写，已取消本局故事接龙。")
		if h.sender.count() != 1 {
			t.Fatalf("zero-segment abort messages = %d, want 1", h.sender.count())
		}
		if h.decodeStory().State != "finished" {
			t.Fatal("zero-segment abort did not finish")
		}
	})
}

func TestStoryTwelveSegmentCapAndHeightModel(t *testing.T) {
	h := newHarness(t)
	users := []int64{10001, 10002, 10003, 10004, 10005, 10006, 10007, 10008}
	for index, user := range users {
		h.names[user] = "玩家" + string(rune('甲'+index))
	}
	h.p.storyKeywords = []string{"灯塔", "纸飞机", "星尘", "旧地图", "时间胶囊"}
	h.p.storyOpenings = []string{"八个朋友围坐在篝火旁，准备讲一个很长的故事。"}
	renderer := h.installRenderer()
	setupStory(h, users...)
	h.sender.clear()
	h.doSend(users[0], "#开始故事接龙")
	game := h.decodeStory()
	if len(game.Keywords) != 12 {
		t.Fatalf("keywords = %d, want 12", len(game.Keywords))
	}
	texts := []string{
		"第一段：The morning light fell over the quiet harbor 港口安静得像一幅画。",
		"第二段：A paper boat drifted past the old lighthouse and 消失在薄雾里，留下谜题。",
		"第三段：星尘落在旧地图上，Map of stars 闪闪发亮，指向森林深处。",
		"第四段：他们沿着溪流走进山谷，听见时钟滴答声 tick tock 从不远处传来。",
		"第五段：一张泛黄的时间胶囊清单 list of memories 被夹在木门缝隙里。",
		"第六段：Night fell quickly and the lanterns began to glow 像一串温暖的星星。",
		"第七段：会说话的猫推开门，purring softly 示意大家跟上它的尾巴。",
		"第八段：地下室里摆满了会发光的贝壳，Shells sang a soft song 和着水声。",
		"第九段：他们发现了一台旧唱片机，music floated through the corridor 飘向远方。",
		"第十段：窗外的雨停了，彩虹横跨海面 A rainbow stretched across the bay 美得让人屏息。",
		"第十一段：时间胶囊里装着一封信，letter to the future 写满了勇气与约定。",
		"第十二段：Finally they sealed the map and promised to meet again 明年今天再见。",
	}
	for index, user := range users[:len(users)] {
		if index >= len(texts) {
			break
		}
		if index == 11 {
			h.sender.clear()
		}
		h.doSend(user, "#续写 "+texts[index])
		if index < 7 {
			continue
		}
	}
	// Writes 9..12 rotate through users[0..3].
	for index := 8; index < 12; index++ {
		user := users[index%len(users)]
		if index == 11 {
			h.sender.clear()
		}
		h.doSend(user, "#续写 "+texts[index])
	}
	finished := h.decodeStory()
	if finished.State != "finished" || len(finished.Segments) != 12 {
		t.Fatalf("12-segment finish = state %s segments %d", finished.State, len(finished.Segments))
	}
	if len(renderer.snapshot()) != 1 {
		t.Fatalf("render requests = %d, want 1 after finish", len(renderer.snapshot()))
	}
	view := buildStoryCardView(finished)
	if view.Height <= cardFixedHeight()+storyBlockHeight(1) {
		t.Fatalf("story height %d is unexpectedly small", view.Height)
	}
	if renderer.snapshot()[0].Options.Height != view.Height {
		t.Fatalf("rendered height = %d, view height = %d", renderer.snapshot()[0].Options.Height, view.Height)
	}
	if len(view.Segments) != 12 {
		t.Fatalf("view segments = %d", len(view.Segments))
	}

	// Height model is monotonic when text grows and matches block arithmetic.
	shortGame := finished
	shortGame.Segments = append([]storySegment(nil), finished.Segments[:1]...)
	shortView := buildStoryCardView(shortGame)
	shortText := shortGame.Segments[0].Text
	longGame := storyGame{
		Opening:  shortGame.Opening,
		Players:  shortGame.Players,
		Segments: []storySegment{{Round: 1, Author: 1, Name: "阿甲", Keyword: "灯塔", Text: shortText + strings.Repeat("长", 120)}},
	}
	longView := buildStoryCardView(longGame)
	if longView.Height <= shortView.Height {
		t.Fatalf("height did not grow: short=%d long=%d", shortView.Height, longView.Height)
	}
	openingLines := wrapCount(shortGame.Opening, storyTextFont, 0, storyTextWidth)
	segLines := wrapCount(shortText, storyTextFont, 0, storyTextWidth)
	longSegLines := wrapCount(longGame.Segments[0].Text, storyTextFont, 0, storyTextWidth)
	pLines := wrapCount(shortView.ParticipantsLine, storyMetaFont, 0, storyTextWidth)
	kLines := wrapCount(shortView.KeywordsLine, storyMetaFont, 0, storyTextWidth)
	if want := storyCardHeight(openingLines, 1, segLines, pLines+kLines); shortView.Height != want {
		t.Fatalf("short view height = %d, want %d", shortView.Height, want)
	}
	_ = longSegLines
	if longView.Height <= cardFixedHeight() {
		t.Fatal("long view height below base")
	}
	// 10-segment mixed long fixture for the offline export test.
	mixed := make([]storySegment, 0, 10)
	for index := 0; index < 10; index++ {
		mixed = append(mixed, storySegment{
			Round: 1, Author: users[index%len(users)], Name: "玩家" + string(rune('甲'+index%8)),
			Keyword: "关键词" + string(rune('A'+index)), Text: texts[index],
		})
	}
	mixedGame := storyGame{Opening: shortGame.Opening, Players: shortGame.Players, Segments: mixed}
	mixedView := buildStoryCardView(mixedGame)
	if mixedView.Height <= 0 || len(mixedView.Segments) != 10 {
		t.Fatalf("mixed view = %+v", mixedView)
	}
	text := storyText(mixedGame)
	for _, want := range []string{"【故事接龙 · 合集】", texts[0], texts[9], "参演者："} {
		mustContain(t, text, want)
	}
}
