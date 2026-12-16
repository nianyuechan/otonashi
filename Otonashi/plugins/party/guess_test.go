package party

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func setupGuess(h *harness, users ...int64) {
	h.t.Helper()
	h.doSend(users[0], "#发起你说我猜")
	for _, user := range users[1:] {
		h.doSend(user, "#加入你说我猜")
	}
}

func TestGuessLobbyLimitsAndScopes(t *testing.T) {
	h := newHarness(t)
	for index := 0; index < 10; index++ {
		h.names[int64(10001+index)] = "玩家" + string(rune('甲'+index))
	}
	h.doSend(10001, "#发起你说我猜")
	mustContain(t, lastText(h.sender), "已创建你说我猜大厅")

	// One player cannot start.
	h.doSend(10001, "#开始你说我猜")
	mustContain(t, lastText(h.sender), "至少需要 2 位玩家才能开始，当前 1 人")

	// Non-member cannot start.
	h.doSend(10009, "#开始你说我猜")
	mustContain(t, lastText(h.sender), "只有已加入大厅的玩家可以开始")

	// Duplicate join is rejected.
	h.doSend(10001, "#加入你说我猜")
	mustContain(t, lastText(h.sender), "你已经在你说我猜大厅里啦")

	for user := int64(10002); user <= 10008; user++ {
		h.doSend(user, "#加入你说我猜")
		mustContain(t, lastText(h.sender), "你已加入你说我猜大厅")
	}
	game := h.decodeGuess()
	if game.State != "lobby" || len(game.Players) != 8 {
		t.Fatalf("lobby = %+v", game)
	}
	// Ninth player rejected.
	h.doSend(10009, "#加入你说我猜")
	mustContain(t, lastText(h.sender), "你说我猜最多 8 位玩家，本局已满")

	// Group-only commands in private chat.
	for _, text := range []string{"#发起你说我猜", "#加入你说我猜", "#开始你说我猜"} {
		result, err := h.send(10009, 0, text)
		mustStop(t, result, err)
		mustContain(t, lastText(h.sender), "请到群里发送对应命令和大家一起游玩。")
	}
	// Group chat rejects private-only 看题目.
	h.doSend(10001, "#看题目")
	mustContain(t, lastText(h.sender), "为防泄密，请私聊我发送该指令查看。")

	// Active lobby message when another user opens one.
	h.doSend(10009, "#发起你说我猜")
	mustContain(t, lastText(h.sender), "正在主持你说我猜（等待加入，8 人）")

	// Starting from an eight-player lobby caps the round count at eight.
	h.doSend(10001, "#开始你说我猜")
	game = h.decodeGuess()
	if game.State != "playing" || game.MaxRounds != 8 || game.Round != 1 || game.Turn != 0 {
		t.Fatalf("8-player start = %+v", game)
	}
}

func TestGuessFullFlowScoringSwapAndFinish(t *testing.T) {
	h := newHarness(t)
	h.names[10001] = "阿甲"
	h.names[10002] = "阿乙"
	h.p.guessBank = []string{"Apple", "Banana"}
	setupGuess(h, 10001, 10002)

	h.sender.clear()
	h.doSend(10001, "#开始你说我猜")
	game := h.decodeGuess()
	if game.State != "playing" || game.Turn != 0 || game.Round != 1 || game.MaxRounds != 2 || game.Swapped {
		t.Fatalf("started game = %+v", game)
	}
	if game.Word == "" || game.Deadline != h.now.Unix()+90 {
		t.Fatalf("started word/deadline = %+v", game)
	}
	timers := h.timers()
	if len(timers) != 1 || timers[0].Kind != "guess" || timers[0].Key != gameKey("guess", testAccount, testGroup) ||
		timers[0].Epoch != game.Epoch || timers[0].Deadline != game.Deadline ||
		timers[0].Account != testAccount || timers[0].Group != testGroup {
		t.Fatalf("guess timer = %+v", timers)
	}
	outgoing := h.sender.snapshot()
	if len(outgoing) != 2 {
		t.Fatalf("begin messages = %d, want 2", len(outgoing))
	}
	if outgoing[0].MessageType != "private" || outgoing[0].UserID != 10001 {
		t.Fatalf("private word target = %+v", outgoing[0])
	}
	mustContain(t, messageText(outgoing[0]), "你的题目是「"+game.Word+"」")
	mustContain(t, messageText(outgoing[0]), "第 1/2 轮")
	if outgoing[1].MessageType != "group" {
		t.Fatalf("group begin message = %+v", outgoing[1])
	}
	mustContain(t, messageText(outgoing[1]), "@10001")
	mustContain(t, messageText(outgoing[1]), "【你说我猜】开始！共 2 位玩家")
	mustContain(t, messageText(outgoing[1]), "每题 90 秒")
	for _, user := range []int64{10001, 10002} {
		if h.store.raw(userKey("guess", testAccount, user)) == nil {
			t.Fatalf("missing guess index for %d", user)
		}
	}

	// Non-describer private peek is refused without deleting the index.
	h.doPrivate(10002, "#看题目")
	mustContain(t, lastText(h.sender), "当前轮不是你出题哦。")
	if h.store.raw(userKey("guess", testAccount, 10002)) == nil {
		t.Fatal("non-describer peek deleted index")
	}
	// Describer can peek privately.
	h.doPrivate(10001, "#看题目")
	mustContain(t, lastText(h.sender), "你的题目是「"+game.Word+"」")
	if h.sender.last().MessageType != "private" {
		t.Fatal("peek reply must be private")
	}

	// Describer cannot answer their own word.
	h.doSend(10001, "#猜 "+game.Word)
	mustContain(t, lastText(h.sender), "出题人不能作答哦")
	// Wrong answer keeps state unchanged.
	h.doSend(10002, "#猜 完全不认识")
	mustContain(t, lastText(h.sender), "不对哦，再想想～")
	if after := h.decodeGuess(); after.Round != 1 || after.Turn != 0 || after.Word != game.Word || after.Epoch != game.Epoch {
		t.Fatalf("wrong answer mutated state: %+v", after)
	}

	// Case-insensitive exact match advances to round 2 and scores both sides.
	h.sender.clear()
	h.doSend(10002, "#猜 "+strings.ToUpper(game.Word))
	round2 := h.decodeGuess()
	if round2.State != "playing" || round2.Round != 2 || round2.Turn != 1 || round2.Swapped || round2.Epoch <= game.Epoch {
		t.Fatalf("round2 = %+v", round2)
	}
	if round2.Players[0].Assist != 1 || round2.Players[0].Score != 1 || round2.Players[0].Correct != 0 ||
		round2.Players[1].Correct != 1 || round2.Players[1].Score != 1 || round2.Players[1].Assist != 0 {
		t.Fatalf("round2 scores = %+v", round2.Players)
	}
	if round2.Word == game.Word || round2.Deadline != h.now.Unix()+90 {
		t.Fatalf("round2 word/deadline = %+v", round2)
	}
	timers = h.timers()
	if len(timers) != 1 || timers[0].Epoch != round2.Epoch || timers[0].Deadline != round2.Deadline {
		t.Fatalf("round2 timer = %+v, want epoch %d deadline %d", timers, round2.Epoch, round2.Deadline)
	}
	round2Messages := h.sender.snapshot()
	if len(round2Messages) != 2 {
		t.Fatalf("round2 messages = %d, want 2", len(round2Messages))
	}
	if round2Messages[0].MessageType != "private" || round2Messages[0].UserID != 10002 {
		t.Fatalf("round2 private word target = %+v", round2Messages[0])
	}
	mustContain(t, messageText(round2Messages[0]), "你的题目是「"+round2.Word+"」")
	mustContain(t, messageText(round2Messages[1]), "@10002")
	mustContain(t, messageText(round2Messages[1]), "答对啦！答案「"+game.Word+"」+1 分，出题人 阿甲 +1 助攻分。")
	mustContain(t, messageText(round2Messages[1]), "第 2/2 轮描述（90 秒）")

	// Only the current describer (now B) can swap, at most once per round.
	h.doSend(10001, "#换词")
	mustContain(t, lastText(h.sender), "只有当前出题人可以换词。")
	h.sender.clear()
	h.doSend(10002, "#换词")
	swapped := h.decodeGuess()
	if !swapped.Swapped || swapped.Word == round2.Word || swapped.Epoch <= round2.Epoch || swapped.Deadline != h.now.Unix()+90 {
		t.Fatalf("swapped game = %+v", swapped)
	}
	timers = h.timers()
	if len(timers) != 1 || timers[0].Epoch != swapped.Epoch {
		t.Fatalf("swap timer = %+v, want epoch %d", timers, swapped.Epoch)
	}
	swapMessages := h.sender.snapshot()
	if len(swapMessages) != 2 || swapMessages[0].MessageType != "private" || swapMessages[0].UserID != 10002 {
		t.Fatalf("swap messages = %+v", swapMessages)
	}
	mustContain(t, messageText(swapMessages[0]), "换词成功：你的新题目是「"+swapped.Word+"」")
	mustContain(t, messageText(swapMessages[1]), "已为 阿乙 更换本轮题目。")
	h.doSend(10002, "#换词")
	mustContain(t, lastText(h.sender), "本轮已经换过词啦")
	// Describer still cannot answer after swapping.
	h.doSend(10002, "#猜 "+swapped.Word)
	mustContain(t, lastText(h.sender), "出题人不能作答哦")

	// Final round: A guesses the swapped word -> game finishes with score card.
	h.sender.clear()
	h.doSend(10001, "#猜 "+strings.ToUpper(swapped.Word))
	finished := h.decodeGuess()
	if finished.State != "finished" {
		t.Fatalf("state after final answer = %+v", finished)
	}
	if finished.Players[0].Score != 2 || finished.Players[0].Correct != 1 || finished.Players[0].Assist != 1 ||
		finished.Players[1].Score != 2 || finished.Players[1].Correct != 1 || finished.Players[1].Assist != 1 {
		t.Fatalf("final scores = %+v", finished.Players)
	}
	if len(h.timers()) != 0 {
		t.Fatalf("finished game left timers: %+v", h.timers())
	}
	for _, user := range []int64{10001, 10002} {
		if h.store.raw(userKey("guess", testAccount, user)) != nil {
			t.Fatalf("finished game left guess index for %d", user)
		}
	}
	finals := h.sender.snapshot()
	if len(finals) != 2 {
		t.Fatalf("finish messages = %d, want 2", len(finals))
	}
	mustContain(t, messageText(finals[0]), "答对啦！答案「"+swapped.Word+"」+1 分")
	mustContain(t, messageText(finals[1]), "【你说我猜 · 积分榜】")
	mustContain(t, messageText(finals[1]), "第 1 名 阿甲：2 分（答对 1 次 · 助攻 1 次）")
	mustContain(t, messageText(finals[1]), "第 2 名 阿乙：2 分（答对 1 次 · 助攻 1 次）")

	// Peek after finish reports no active participation.
	h.doPrivate(10001, "#看题目")
	mustContain(t, lastText(h.sender), "你当前没有参与进行中的你说我猜对局。")
}

func TestGuessPrivateDeliveryFailureAndPrivateSwap(t *testing.T) {
	h := newHarness(t)
	h.names[10001] = "阿甲"
	h.names[10002] = "阿乙"
	h.p.guessBank = []string{"Apple", "香蕉", "橘子", "葡萄", "草莓", "西瓜"}
	setupGuess(h, 10001, 10002)

	h.sender.clear()
	h.sender.failPrivate = true
	h.doSend(10001, "#开始你说我猜")
	game := h.decodeGuess()
	if count := h.sender.count(); count != 1 {
		t.Fatalf("messages with failed private = %d, want 1", count)
	}
	mustContain(t, lastText(h.sender), "私聊发题失败，请出题人私聊发送 #看题目 查看题目。")
	if h.sender.last().MessageType != "group" {
		t.Fatal("failed private delivery should leave only the group message")
	}

	// Once private sending works again, pepper fallback shows the word.
	h.sender.failPrivate = false
	h.doPrivate(10001, "#看题目")
	mustContain(t, lastText(h.sender), "「"+game.Word+"」")

	// Swap triggered from private chat finds the group through the user index.
	h.sender.clear()
	h.doPrivate(10001, "#换词")
	swapped := h.decodeGuess()
	if !swapped.Swapped || swapped.Word == game.Word {
		t.Fatalf("private swap did not change word: %+v", swapped)
	}
	if h.sender.last().MessageType != "private" || h.sender.last().UserID != 10001 {
		t.Fatalf("private swap reply = %+v", h.sender.last())
	}
	mustContain(t, lastText(h.sender), "已更换题目")
	privateSawNewWord := false
	for _, item := range h.sender.snapshot() {
		if item.MessageType == "private" && strings.Contains(messageText(item), "换词成功：你的新题目是「"+swapped.Word+"」") {
			privateSawNewWord = true
		}
	}
	if !privateSawNewWord {
		t.Fatal("private swap did not send the new word privately")
	}
	if len(h.timers()) != 1 || h.timers()[0].Epoch != swapped.Epoch {
		t.Fatalf("private swap timer = %+v, want epoch %d", h.timers(), swapped.Epoch)
	}
	// Non-describer cannot swap privately.
	h.doPrivate(10002, "#换词")
	mustContain(t, lastText(h.sender), "只有当前出题人可以换词。")

	// Private chat without a participant index reports no active game.
	h.doPrivate(10003, "#换词")
	mustContain(t, lastText(h.sender), "你当前没有参与进行中的你说我猜对局。")
	// Corrupt index is cleaned up with the stale message.
	if err := h.store.Set(context.Background(), userKey("guess", testAccount, 10003), []byte("{bad"), userIndexTTL); err != nil {
		t.Fatal(err)
	}
	h.doPrivate(10003, "#换词")
	mustContain(t, lastText(h.sender), "这条出题记录已失效，请重新参与一局。")
	if h.store.raw(userKey("guess", testAccount, 10003)) != nil {
		t.Fatal("corrupt guess index not deleted")
	}
}

func TestGuessSkipAbortPermissions(t *testing.T) {
	h := newHarness(t)
	h.names[10001] = "阿甲"
	h.names[10002] = "阿乙"
	h.p.guessBank = []string{"Apple", "香蕉", "橘子", "葡萄", "草莓", "西瓜"}
	setupGuess(h, 10001, 10002)
	h.sender.clear()
	h.doSend(10001, "#开始你说我猜")
	game := h.decodeGuess()
	firstWord := game.Word

	// Non-describer, non-host cannot skip.
	h.doSend(10002, "#跳过本词")
	mustContain(t, lastText(h.sender), "只有当前出题人或发起者可以跳过本词。")
	if after := h.decodeGuess(); after.Round != 1 || after.Word != firstWord {
		t.Fatal("unauthorised skip mutated state")
	}

	// Describer skip advances without scoring.
	h.sender.clear()
	h.doSend(10001, "#跳过本词")
	round2 := h.decodeGuess()
	if round2.Round != 2 || round2.Turn != 1 || round2.Players[0].Score != 0 || round2.Players[1].Score != 0 {
		t.Fatalf("after describer skip = %+v", round2)
	}
	mustContain(t, lastText(h.sender), "已跳过本题，答案「"+firstWord+"」。")
	mustContain(t, lastText(h.sender), "@10002")
	mustContain(t, lastText(h.sender), "请开始第 2/2 轮描述（90 秒）。")
	if len(h.timers()) != 1 || h.timers()[0].Epoch != round2.Epoch {
		t.Fatalf("skip timer = %+v", h.timers())
	}

	// Host skip is allowed even when not the current describer; final round
	// finishes with announcement plus score card/fallback text.
	h.sender.clear()
	h.doSend(10001, "#跳过本词")
	finished := h.decodeGuess()
	if finished.State != "finished" {
		t.Fatalf("host final skip state = %+v", finished)
	}
	messages := h.sender.snapshot()
	if len(messages) != 2 {
		t.Fatalf("final skip messages = %d, want 2", len(messages))
	}
	mustContain(t, messageText(messages[0]), "已跳过本题，答案「"+round2.Word+"」。")
	mustContain(t, messageText(messages[1]), "【你说我猜 · 积分榜】")
	mustContain(t, messageText(messages[1]), "0 分")
	if len(h.timers()) != 0 {
		t.Fatalf("final skip left timers: %+v", h.timers())
	}

	// Abort permissions: ordinary member denied, admin allowed.
	h2 := newHarness(t)
	h2.names[10001] = "阿甲"
	h2.names[10002] = "阿乙"
	h2.names[10003] = "阿丙"
	setupGuess(h2, 10001, 10002)
	h2.doSend(10001, "#开始你说我猜")
	h2.doSend(10002, "#结束你说我猜")
	mustContain(t, lastText(h2.sender), "只有发起者或管理员可以结束你说我猜。")
	if h2.decodeGuess().State != "playing" {
		t.Fatal("unauthorised abort changed state")
	}
	h2.perms = sdk.Permissions{IsOwner: true}
	h2.doSend(10003, "#结束你说我猜")
	h2.perms = sdk.Permissions{}
	mustContain(t, lastText(h2.sender), "已结束本局你说我猜。")
	if h2.decodeGuess().State != "finished" || len(h2.timers()) != 0 {
		t.Fatalf("abort state/timers = %+v %+v", h2.decodeGuess(), h2.timers())
	}
	for _, user := range []int64{10001, 10002} {
		if h2.store.raw(userKey("guess", testAccount, user)) != nil {
			t.Fatalf("abort left guess index for %d", user)
		}
	}
	// Lobby abort is allowed for the host.
	h3 := newHarness(t)
	h3.doSend(10001, "#发起你说我猜")
	h3.doSend(10001, "#结束你说我猜")
	mustContain(t, lastText(h3.sender), "已结束本局你说我猜。")
	h3.doSend(10001, "#结束你说我猜")
	mustContain(t, lastText(h3.sender), "当前没有进行中的你说我猜对局。")
}

func TestGuessTimeoutExpiryCardOriginAndSwitches(t *testing.T) {
	h := newHarness(t)
	h.names[10001] = "阿甲"
	h.names[10002] = "阿乙"
	h.p.guessBank = []string{"Apple", "香蕉", "橘子", "葡萄", "草莓", "西瓜"}
	setupGuess(h, 10001, 10002)
	renderer := h.installRenderer()
	original := testCardPNG()
	originalURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(original)
	var backgroundRequests []BackgroundImageRequest
	h.backgroundFn = func(_ context.Context, request BackgroundImageRequest) BackgroundImage {
		backgroundRequests = append(backgroundRequests, request)
		return BackgroundImage{URI: originalURI, Original: original, OriginalMIME: "image/png"}
	}
	h.doSend(10001, "#开始你说我猜")
	game := h.decodeGuess()
	firstWord := game.Word
	timer := h.timers()[0]

	// Not due yet: tick does nothing.
	h.now = h.now.Add(30 * time.Second)
	h.sender.clear()
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	if h.sender.count() != 0 || h.decodeGuess().Round != 1 {
		t.Fatal("early tick acted on a future timer")
	}

	// First timeout advances to round 2 and schedules a new deadline.
	h.now = h.now.Add(61 * time.Second)
	h.sender.clear()
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	round2 := h.decodeGuess()
	if round2.State != "playing" || round2.Round != 2 || round2.Turn != 1 || round2.Epoch <= timer.Epoch {
		t.Fatalf("after first timeout = %+v", round2)
	}
	if round2.Deadline != h.now.Unix()+90 {
		t.Fatalf("round2 deadline = %d, want %d", round2.Deadline, h.now.Unix()+90)
	}
	updated := h.timers()
	if len(updated) != 1 || updated[0].Epoch != round2.Epoch || updated[0].Deadline != round2.Deadline {
		t.Fatalf("timers after timeout advance = %+v", updated)
	}
	if len(renderer.snapshot()) != 0 {
		t.Fatal("advance must not render a card")
	}
	outgoing := h.sender.snapshot()
	if len(outgoing) != 2 {
		t.Fatalf("timeout advance messages = %d, want 2", len(outgoing))
	}
	if outgoing[0].MessageType != "private" || outgoing[0].UserID != 10002 {
		t.Fatalf("timeout private message = %+v", outgoing[0])
	}
	mustContain(t, messageText(outgoing[0]), "「"+round2.Word+"」")
	mustContain(t, messageText(outgoing[1]), "⏰ 时间到！本题答案「"+firstWord+"」")
	mustContain(t, messageText(outgoing[1]), "@10002")
	mustContain(t, messageText(outgoing[1]), "第 2/2 轮描述（90 秒）")
	if len(backgroundRequests) != 0 {
		t.Fatal("background should not be requested before a card is rendered")
	}

	// Second timeout ends the game and sends the glass score card.
	h.now = h.now.Add(91 * time.Second)
	h.sender.clear()
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	finished := h.decodeGuess()
	if finished.State != "finished" {
		t.Fatalf("after second timeout = %+v", finished)
	}
	if len(h.timers()) != 0 {
		t.Fatalf("finished timeout left timers: %+v", h.timers())
	}
	requests := renderer.snapshot()
	if len(requests) != 1 {
		t.Fatalf("timeout cards rendered = %d, want 1", len(requests))
	}
	if requests[0].Options.Height != 344 || requests[0].Options.Width != 760 || requests[0].Options.CaptureSelector != ".card" {
		t.Fatalf("score card options = %+v", requests[0].Options)
	}
	mustContain(t, requests[0].HTML, "你说我猜 · 积分榜")
	if len(backgroundRequests) != 1 || backgroundRequests[0].UserID != 0 || backgroundRequests[0].GroupID != testGroup {
		t.Fatalf("task background requests = %+v", backgroundRequests)
	}
	finalMessages := h.sender.snapshot()
	if len(finalMessages) != 2 {
		t.Fatalf("final timeout messages = %d, want 2", len(finalMessages))
	}
	mustContain(t, messageText(finalMessages[0]), "⏰ 时间到！本题答案「"+round2.Word+"」，本轮无人猜中。")
	if finalMessages[1].MessageType != "group" || len(finalMessages[1].Message) != 1 || finalMessages[1].Message[0].Type != "image" {
		t.Fatalf("final card message = %+v", finalMessages[1])
	}

	// The task-sent card also stores a group-scoped origin receipt.
	messageID := h.sender.lastMessageID()
	receipt := h.store.raw(pluginkit.OriginMessageKey(testAccount, messageID))
	if len(receipt) == 0 {
		t.Fatal("task card origin receipt missing")
	}
	h.sender.clear()
	replyCtx := h.contextWithSegments(10003, testGroup, sdk.Reply(messageID), sdk.Text("#查看原图"))
	result, err := h.run(replyCtx)
	mustStop(t, result, err)
	if h.sender.count() != 1 {
		t.Fatalf("origin replies = %d, want 1", h.sender.count())
	}
	var originImage sdk.Segment
	for _, segment := range h.sender.last().Message {
		if segment.Type == "image" {
			originImage = segment
		}
	}
	decoded, _, err := pluginkit.DecodeCardBytes(originImage)
	if err != nil || string(decoded) != string(original) {
		t.Fatalf("task card origin image mismatch: %v", err)
	}

	// A further tick does not re-send anything.
	h.sender.clear()
	beforeRequests := len(renderer.snapshot())
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	if h.sender.count() != 0 || len(renderer.snapshot()) != beforeRequests {
		t.Fatal("completed timeout re-triggered notifications")
	}
}

func TestGuessTimeoutStaleEpochAndSwitchGating(t *testing.T) {
	h := newHarness(t)
	h.names[10001] = "阿甲"
	h.names[10002] = "阿乙"
	h.p.guessBank = []string{"Apple", "香蕉", "橘子", "葡萄"}
	setupGuess(h, 10001, 10002)
	h.doSend(10001, "#开始你说我猜")
	game := h.decodeGuess()
	key := gameKey("guess", testAccount, testGroup)

	// A stale timer epoch is removed without touching the game or notifying.
	stale := timerItem{Kind: "guess", Key: key, Account: testAccount, Group: testGroup, Epoch: game.Epoch + 99, Deadline: h.now.Unix() - 5}
	if err := upsertTimer(context.Background(), h.store, stale); err != nil {
		t.Fatal(err)
	}
	h.sender.clear()
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	if len(h.timers()) != 0 {
		t.Fatalf("stale timer not removed: %+v", h.timers())
	}
	if h.sender.count() != 0 {
		t.Fatal("stale timer sent a notification")
	}
	if after := h.decodeGuess(); after.State != "playing" || after.Epoch != game.Epoch || after.Round != 1 {
		t.Fatalf("stale timer mutated state: %+v", after)
	}

	// When guess_enabled turns false, due timers are dropped without messages.
	h.setConfigBool("guess_enabled", false)
	due := timerItem{Kind: "guess", Key: key, Account: testAccount, Group: testGroup, Epoch: game.Epoch, Deadline: h.now.Unix() - 1}
	if err := upsertTimer(context.Background(), h.store, due); err != nil {
		t.Fatal(err)
	}
	h.sender.clear()
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	if len(h.timers()) != 0 || h.sender.count() != 0 {
		t.Fatalf("split-off tick timers=%+v messages=%d", h.timers(), h.sender.count())
	}
	if after := h.decodeGuess(); after.State != "playing" || after.Round != 1 {
		t.Fatalf("split-off tick mutated state: %+v", after)
	}

	// When the master switch is off, the timer index is left untouched.
	h.setConfigBool("enabled", false)
	if err := upsertTimer(context.Background(), h.store, due); err != nil {
		t.Fatal(err)
	}
	h.sender.clear()
	if err := h.tick(); err != nil {
		t.Fatal(err)
	}
	if len(h.timers()) != 1 || h.sender.count() != 0 {
		t.Fatalf("master-off tick timers=%+v messages=%d", h.timers(), h.sender.count())
	}
}
