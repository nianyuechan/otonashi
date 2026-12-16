package party

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func setupTrivia(h *harness, users ...int64) {
	h.t.Helper()
	h.doSend(users[0], "#发起一站到底")
	for _, user := range users[1:] {
		h.doSend(user, "#加入一站到底")
	}
}

func smallTriviaBank() []triviaQuestion {
	return []triviaQuestion{
		{Prompt: "第一题：测试题一？", Options: [4]string{"甲", "乙", "丙", "丁"}, Answer: 1},
		{Prompt: "第二题：测试题二？", Options: [4]string{"子", "丑", "寅", "卯"}, Answer: 2},
		{Prompt: "第三题：测试题三？", Options: [4]string{"东", "南", "西", "北"}, Answer: 0},
		{Prompt: "第四题：测试题四？", Options: [4]string{"春", "夏", "秋", "冬"}, Answer: 3},
	}
}

func currentTrivia(h *harness) (triviaGame, triviaQuestion) {
	h.t.Helper()
	game := h.decodeTrivia()
	question, ok := h.p.triviaQuestionAt(game)
	if !ok {
		h.t.Fatalf("cannot read current trivia question from %+v", game)
	}
	return game, question
}

func triviaLetter(index int) string {
	return string(rune('A' + index))
}

func TestTriviaLobbyLimitsAndScopes(t *testing.T) {
	h := newHarness(t)
	for index := 0; index < 11; index++ {
		h.names[int64(10001+index)] = "玩家" + string(rune('甲'+index))
	}
	h.doSend(10001, "#发起一站到底")
	mustContain(t, lastText(h.sender), "已创建一站到底大厅，你是 1 号玩家")

	// One player cannot start.
	h.doSend(10001, "#开始一站到底")
	mustContain(t, lastText(h.sender), "至少需要 2 位玩家才能开始，当前 1 人")
	h.doSend(10008, "#开始一站到底")
	mustContain(t, lastText(h.sender), "只有已加入大厅的玩家可以开始")
	h.doSend(10001, "#加入一站到底")
	mustContain(t, lastText(h.sender), "你已经在一站到底大厅里啦")

	for user := int64(10002); user <= 10010; user++ {
		h.doSend(user, "#加入一站到底")
		mustContain(t, lastText(h.sender), "你已加入一站到底大厅")
	}
	game := h.decodeTrivia()
	if game.State != "lobby" || len(game.Players) != 10 {
		t.Fatalf("lobby = %+v", game)
	}
	h.doSend(10011, "#加入一站到底")
	mustContain(t, lastText(h.sender), "一站到底最多 10 位玩家，本局已满")

	// Group-only scopes.
	for _, text := range []string{"#发起一站到底", "#加入一站到底", "#开始一站到底", "#答 A", "#结束一站到底"} {
		result, err := h.send(10011, 0, text)
		mustStop(t, result, err)
		mustContain(t, lastText(h.sender), "请到群里发送对应命令和大家一起游玩。")
	}
	h.doSend(10011, "#发起一站到底")
	mustContain(t, lastText(h.sender), "正在主持一站到底（等待加入，10 人）")

	h.doSend(10001, "#开始一站到底")
	game = h.decodeTrivia()
	if game.State != "playing" || len(game.Deck) != len(h.p.triviaBank) || game.Turn != 0 || game.QuestionPos != 0 {
		t.Fatalf("started trivia = %+v", game)
	}
}

func TestTriviaFullFlowDeckExhaustedTie(t *testing.T) {
	h := newHarness(t)
	h.names[10001] = "阿甲"
	h.names[10002] = "阿乙"
	h.names[10003] = "阿丙"
	h.p.triviaBank = smallTriviaBank()[:3]
	setupTrivia(h, 10001, 10002, 10003)

	h.sender.clear()
	h.doSend(10001, "#开始一站到底")
	game, question := currentTrivia(h)
	if game.State != "playing" || game.Turn != 0 || game.QuestionPos != 0 || game.Deadline != h.now.Unix()+20 {
		t.Fatalf("started game = %+v", game)
	}
	if question.Prompt != "第一题：测试题一？" && !strings.HasPrefix(question.Prompt, "第") {
		t.Fatalf("unexpected question = %+v", question)
	}
	if question.Options[question.Answer] == "" {
		t.Fatalf("invalid current question: %+v", question)
	}
	startMsg := lastText(h.sender)
	mustContain(t, startMsg, "@10001")
	mustContain(t, startMsg, question.Prompt)
	mustContain(t, startMsg, "A. "+question.Options[0])
	mustContain(t, startMsg, "D. "+question.Options[3])
	mustContain(t, startMsg, "20 秒")
	timers := h.timers()
	if len(timers) != 1 || timers[0].Kind != "trivia" || timers[0].Epoch != game.Epoch ||
		timers[0].Deadline != game.Deadline || timers[0].Key != gameKey("trivia", testAccount, testGroup) {
		t.Fatalf("trivia timer = %+v", timers)
	}

	// Only the current player can answer.
	h.doSend(10002, "#答 A")
	mustContain(t, lastText(h.sender), "现在轮到 阿甲 作答")
	if after := h.decodeTrivia(); after.Turn != 0 || after.Epoch != game.Epoch {
		t.Fatal("out-of-turn answer mutated state")
	}
	// Malformed tokens are rejected without touching state.
	for _, bad := range []string{"#答 ab", "#答 Z", "#答 1"} {
		h.doSend(10001, bad)
		mustContain(t, lastText(h.sender), "请回复 #答 A/B/C/D 选择答案。")
	}
	if after := h.decodeTrivia(); after.Turn != 0 || after.Epoch != game.Epoch || after.Players[0].Correct != 0 {
		t.Fatal("malformed answer mutated state")
	}

	// Correct answer with lowercase letter advances to the next alive player.
	h.sender.clear()
	correctLetter := triviaLetter(question.Answer)
	h.doSend(10001, "#答 "+strings.ToLower(correctLetter))
	game, question2 := currentTrivia(h)
	if game.QuestionPos != 1 || game.Turn != 1 || game.Players[0].Correct != 1 || game.Deadline != h.now.Unix()+20 || game.Epoch <= 1 {
		t.Fatalf("after correct answer = %+v", game)
	}
	msg := lastText(h.sender)
	mustContain(t, msg, "答对了！正确答案是 "+correctLetter+". "+question.Options[question.Answer])
	mustContain(t, msg, "@10002")
	mustContain(t, msg, question2.Prompt)
	timers = h.timers()
	if len(timers) != 1 || timers[0].Epoch != game.Epoch || timers[0].Deadline != game.Deadline {
		t.Fatalf("timer after correct = %+v, want epoch %d", timers, game.Epoch)
	}

	// Turn owner cannot answer twice; B is now the turn owner.
	h.doSend(10001, "#答 "+triviaLetter(question2.Answer))
	mustContain(t, lastText(h.sender), "现在轮到 阿乙 作答")

	// Wrong answer eliminates B and reveals the correct option.
	wrongLetter := triviaLetter((question2.Answer + 1) % 4)
	h.sender.clear()
	h.doSend(10002, "#答 "+wrongLetter)
	game, question3 := currentTrivia(h)
	if game.QuestionPos != 2 || game.Turn != 2 || !game.Players[1].Eliminated {
		t.Fatalf("after wrong answer = %+v", game)
	}
	msg = lastText(h.sender)
	mustContain(t, msg, "答错了，正确答案是 "+triviaLetter(question2.Answer)+". "+question2.Options[question2.Answer])
	mustContain(t, msg, "阿乙 淘汰出局")
	mustContain(t, msg, "@10003")
	mustContain(t, msg, question3.Prompt)
	if alive := triviaAliveCount(game.Players); alive != 2 {
		t.Fatalf("alive count = %d, want 2", alive)
	}

	// Answering the final bank question correctly exhausts the deck while two
	// players are alive: both become tied winners without panicking.
	h.sender.clear()
	h.doSend(10003, "#答 "+triviaLetter(question3.Answer))
	finished := h.decodeTrivia()
	if finished.State != "finished" {
		t.Fatalf("deck exhaustion state = %+v", finished)
	}
	if len(h.timers()) != 0 {
		t.Fatalf("finished trivia left timers: %+v", h.timers())
	}
	messages := h.sender.snapshot()
	if len(messages) != 2 {
		t.Fatalf("deck exhaustion messages = %d, want 2", len(messages))
	}
	first := messageText(messages[0])
	mustContain(t, first, "答对了，正确答案是 "+triviaLetter(question3.Answer)+". "+question3.Options[question3.Answer])
	mustContain(t, first, "题库已答完，共同存活者并列站神：阿甲、阿丙！")
	second := messageText(messages[1])
	mustContain(t, second, "【一站到底 · 站神战绩】")
	mustContain(t, second, "站神：阿甲、阿丙")
	mustContain(t, second, "· 阿甲：答对 1 题（站神）")
	mustContain(t, second, "· 阿丙：答对 1 题（站神）")
	mustContain(t, second, "· 阿乙：答对 0 题（已淘汰）")
	// Rows sorted by winners, then correct count desc.
	idxA := strings.Index(second, "阿甲")
	idxC := strings.Index(second, "阿丙")
	idxB := strings.Index(second, "阿乙")
	if !(idxA >= 0 && idxA < idxC && idxC < idxB) {
		t.Fatalf("unexpected tie ordering: %q", second)
	}
}

func TestTriviaTwoPlayerWrongEliminationWinnerCard(t *testing.T) {
	h := newHarness(t)
	h.names[10001] = "阿甲"
	h.names[10002] = "阿乙"
	h.p.triviaBank = smallTriviaBank()[:2]
	renderer := h.installRenderer()
	setupTrivia(h, 10001, 10002)
	h.sender.clear()
	h.doSend(10001, "#开始一站到底")
	game, question := currentTrivia(h)
	h.doSend(10001, "#答 "+triviaLetter(question.Answer))
	game, question2 := currentTrivia(h)
	if game.Turn != 1 || game.QuestionPos != 1 || game.Players[0].Correct != 1 {
		t.Fatalf("after A correct = %+v", game)
	}

	h.sender.clear()
	wrong := triviaLetter((question2.Answer + 1) % 4)
	h.doSend(10002, "#答 "+wrong)
	finished := h.decodeTrivia()
	if finished.State != "finished" {
		t.Fatalf("state = %+v", finished)
	}
	requests := renderer.snapshot()
	if len(requests) != 1 {
		t.Fatalf("winner card render requests = %d, want 1", len(requests))
	}
	request := requests[0]
	if request.Options.Width != 760 || request.Options.Height != 344 || request.Options.CaptureSelector != ".card" {
		t.Fatalf("winner card options = %+v", request.Options)
	}
	mustContain(t, request.HTML, "一站到底 · 站神战绩")
	mustContain(t, request.HTML, "站神诞生")
	mustContain(t, request.HTML, "站神：阿甲")
	mustContain(t, request.HTML, "已淘汰")
	mustContain(t, request.HTML, "答对 1 题")
	if strings.Contains(request.HTML, `style="`) || strings.Contains(request.HTML, "https://") {
		t.Fatal("trivia card contains inline style or external URL")
	}
	outgoing := h.sender.snapshot()
	if len(outgoing) != 2 {
		t.Fatalf("winner messages = %d, want 2", len(outgoing))
	}
	mustContain(t, messageText(outgoing[0]), "答错了，正确答案是 "+triviaLetter(question2.Answer)+". "+question2.Options[question2.Answer])
	mustContain(t, messageText(outgoing[0]), "阿乙 淘汰出局，站神：阿甲！")
	if len(outgoing[1].Message) != 1 || outgoing[1].Message[0].Type != "image" {
		t.Fatalf("winner card message = %+v", outgoing[1])
	}
	if len(h.timers()) != 0 {
		t.Fatalf("winner game left timers: %+v", h.timers())
	}
}

func TestTriviaTimeoutExpiryAndFallback(t *testing.T) {
	h := newHarness(t)
	h.names[10001] = "阿甲"
	h.names[10002] = "阿乙"
	h.names[10003] = "阿丙"
	h.p.triviaBank = smallTriviaBank()
	setupTrivia(h, 10001, 10002, 10003)
	h.doSend(10001, "#开始一站到底")
	game, question := currentTrivia(h)

	// Early tick does nothing.
	h.now = h.now.Add(10 * time.Second)
	h.sender.clear()
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	if h.sender.count() != 0 || h.decodeTrivia().Epoch != game.Epoch {
		t.Fatal("early tick acted on trivia timer")
	}

	// First timeout eliminates A and advances to B.
	h.now = h.now.Add(11 * time.Second)
	h.sender.clear()
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	afterA := h.decodeTrivia()
	if afterA.State != "playing" || afterA.Turn != 1 || afterA.QuestionPos != 1 || !afterA.Players[0].Eliminated {
		t.Fatalf("after A timeout = %+v", afterA)
	}
	_, question2 := currentTrivia(h)
	messages := h.sender.snapshot()
	if len(messages) != 1 {
		t.Fatalf("timeout advance messages = %d, want 1", len(messages))
	}
	text := messageText(messages[0])
	mustContain(t, text, "⏰ 时间到！阿甲 未作答，正确答案是 "+triviaLetter(question.Answer)+". "+question.Options[question.Answer])
	mustContain(t, text, "阿甲 淘汰出局")
	mustContain(t, text, "@10002")
	mustContain(t, text, question2.Prompt)
	timers := h.timers()
	if len(timers) != 1 || timers[0].Epoch != afterA.Epoch || timers[0].Deadline != h.now.Unix()+20 {
		t.Fatalf("timer after A timeout = %+v", timers)
	}

	// Second timeout eliminates B; only C remains and wins with a card fallback.
	h.now = h.now.Add(21 * time.Second)
	h.sender.clear()
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	finished := h.decodeTrivia()
	if finished.State != "finished" {
		t.Fatalf("after B timeout = %+v", finished)
	}
	if len(h.timers()) != 0 {
		t.Fatalf("finished timeout left timers: %+v", h.timers())
	}
	messages = h.sender.snapshot()
	if len(messages) != 2 {
		t.Fatalf("winner timeout messages = %d, want 2", len(messages))
	}
	text = messageText(messages[0])
	mustContain(t, text, "⏰ 时间到！阿乙 未作答，正确答案是 "+triviaLetter(question2.Answer)+". "+question2.Options[question2.Answer])
	mustContain(t, text, "阿乙 淘汰出局。站神：阿丙！")
	fallback := messageText(messages[1])
	mustContain(t, fallback, "【一站到底 · 站神战绩】")
	mustContain(t, fallback, "站神：阿丙")
	mustContain(t, fallback, "· 阿丙：答对 0 题（站神）")

	// No duplicate notifications on the next tick.
	h.sender.clear()
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	if h.sender.count() != 0 {
		t.Fatal("finished trivia timeout repeated notifications")
	}
}

func TestTriviaAbortPermissionsAndStaleTimer(t *testing.T) {
	h := newHarness(t)
	h.names[10001] = "阿甲"
	h.names[10002] = "阿乙"
	h.names[10003] = "阿丙"
	h.p.triviaBank = smallTriviaBank()
	setupTrivia(h, 10001, 10002)
	h.doSend(10001, "#开始一站到底")

	h.doSend(10002, "#结束一站到底")
	mustContain(t, lastText(h.sender), "只有发起者或管理员可以结束一站到底。")
	if h.decodeTrivia().State != "playing" {
		t.Fatal("unauthorised abort changed state")
	}
	h.perms = sdk.Permissions{IsMaster: true}
	h.doSend(10003, "#结束一站到底")
	h.perms = sdk.Permissions{}
	mustContain(t, lastText(h.sender), "已结束本局一站到底。")
	if h.decodeTrivia().State != "finished" || len(h.timers()) != 0 {
		t.Fatalf("abort cleanup state=%+v timers=%+v", h.decodeTrivia(), h.timers())
	}
	h.doSend(10001, "#结束一站到底")
	mustContain(t, lastText(h.sender), "当前没有进行中的一站到底对局。")

	// Lobby abort is allowed for the host.
	h2 := newHarness(t)
	h2.doSend(10001, "#发起一站到底")
	h2.doSend(10001, "#结束一站到底")
	mustContain(t, lastText(h2.sender), "已结束本局一站到底。")

	// Stale trivia timer is dropped without touching state.
	h3 := newHarness(t)
	h3.p.triviaBank = smallTriviaBank()
	setupTrivia(h3, 10001, 10002)
	h3.doSend(10001, "#开始一站到底")
	game := h3.decodeTrivia()
	key := gameKey("trivia", testAccount, testGroup)
	stale := timerItem{Kind: "trivia", Key: key, Account: testAccount, Group: testGroup, Epoch: game.Epoch + 5, Deadline: h3.now.Unix() - 1}
	if err := upsertTimer(context.Background(), h3.store, stale); err != nil {
		t.Fatal(err)
	}
	h3.sender.clear()
	if err := h3.tick(); err != nil {
		t.Fatal(err)
	}
	if len(h3.timers()) != 0 || h3.sender.count() != 0 {
		t.Fatalf("stale trivia timer timers=%+v messages=%d", h3.timers(), h3.sender.count())
	}
	if after := h3.decodeTrivia(); after.State != "playing" || after.Epoch != game.Epoch || after.Turn != 0 {
		t.Fatalf("stale trivia timer mutated state: %+v", after)
	}

	// trivia_enabled=false drops due timers silently.
	h3.setConfigBool("trivia_enabled", false)
	due := timerItem{Kind: "trivia", Key: key, Account: testAccount, Group: testGroup, Epoch: game.Epoch, Deadline: h3.now.Unix() - 1}
	if err := upsertTimer(context.Background(), h3.store, due); err != nil {
		t.Fatal(err)
	}
	h3.sender.clear()
	if err := h3.tick(); err != nil {
		t.Fatal(err)
	}
	if len(h3.timers()) != 0 || h3.sender.count() != 0 {
		t.Fatalf("disabled trivia tick timers=%+v messages=%d", h3.timers(), h3.sender.count())
	}
	if after := h3.decodeTrivia(); after.State != "playing" || after.Epoch != game.Epoch {
		t.Fatalf("disabled trivia tick mutated state: %+v", after)
	}
}
