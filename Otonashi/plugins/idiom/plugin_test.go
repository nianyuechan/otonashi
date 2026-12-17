package idiom

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestPuzzleBankIntegrity(t *testing.T) {
	if len(puzzles) < 200 {
		t.Fatalf("puzzle count = %d, want at least 200", len(puzzles))
	}
	answers := map[string]bool{}
	clues := map[string]bool{}
	for index, q := range puzzles {
		if !isFourHan(q.answer) {
			t.Fatalf("puzzle %d answer %q is not four Han characters", index, q.answer)
		}
		if strings.TrimSpace(q.clue) == "" || strings.TrimSpace(q.hint) == "" {
			t.Fatalf("puzzle %d %q has empty clue or hint", index, q.answer)
		}
		if answers[q.answer] {
			t.Fatalf("duplicate idiom %q", q.answer)
		}
		answers[q.answer] = true
		key := strings.TrimSpace(q.clue)
		if clues[key] {
			t.Fatalf("duplicate clue %q", key)
		}
		clues[key] = true
	}
	if puzzles[0].answer != "画蛇添足" || puzzles[1].answer != "鸡飞狗跳" {
		t.Fatalf("existing leading puzzles changed: %q %q", puzzles[0].answer, puzzles[1].answer)
	}
}

func TestDescriptorSchemaAndRules(t *testing.T) {
	built := New()
	descriptor := built.Descriptor()
	if descriptor.ID != PluginID || descriptor.Priority != Priority || len(descriptor.Events) != 1 || descriptor.Events[0] != "message" {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	caps := map[sdk.Capability]bool{}
	for _, capability := range descriptor.Capabilities {
		caps[capability] = true
	}
	if len(descriptor.Capabilities) != 3 || !caps[sdk.CapabilityMessages] || !caps[sdk.CapabilityStorage] || !caps[sdk.CapabilityRender] {
		t.Fatalf("capabilities = %v, want messages/storage/render", descriptor.Capabilities)
	}
	provider, ok := built.(sdk.ConfigSchemaProvider)
	if !ok {
		t.Fatal("plugin does not implement ConfigSchemaProvider")
	}
	schema := provider.ConfigSchema()
	if err := schema.Validate(); err != nil {
		t.Fatalf("schema invalid: %v", err)
	}
	if len(schema.Fields) != 3 {
		t.Fatalf("schema fields = %+v", schema.Fields)
	}
	want := []struct {
		key  string
		kind sdk.ConfigFieldKind
		def  any
	}{
		{"enabled", sdk.ConfigFieldBool, true},
		{"use_picture", sdk.ConfigFieldBool, true},
		{"round_seconds", sdk.ConfigFieldInt, defaultRoundSeconds},
	}
	for index, expected := range want {
		field := schema.Fields[index]
		if field.Key != expected.key || field.Kind != expected.kind || field.Default != expected.def || field.Title == "" || field.Description == "" {
			t.Fatalf("schema field[%d] = %+v, want %+v", index, field, expected)
		}
	}
	if schema.Fields[2].Min == nil || schema.Fields[2].Max == nil || *schema.Fields[2].Min != minRoundSeconds || *schema.Fields[2].Max != maxRoundSeconds {
		t.Fatalf("round_seconds bounds = %+v", schema.Fields[2])
	}

	defaults := configFor(nil)
	if !defaults.Enabled || !defaults.UsePicture || defaults.RoundSeconds != 60 {
		t.Fatalf("default config = %+v", defaults)
	}
	overridden := configFor(configWith(map[string]any{
		"enabled": false, "use_picture": false, "round_seconds": 10,
	}))
	if overridden.Enabled || overridden.UsePicture || overridden.RoundSeconds != 10 {
		t.Fatalf("overridden config = %+v", overridden)
	}
	if got := configFor(configWith(map[string]any{"round_seconds": 0})); got.RoundSeconds != minRoundSeconds {
		t.Fatalf("low round clamp = %d", got.RoundSeconds)
	}
	if got := configFor(configWith(map[string]any{"round_seconds": 99999})); got.RoundSeconds != maxRoundSeconds {
		t.Fatalf("high round clamp = %d", got.RoundSeconds)
	}
	if got := configFor(configWith(map[string]any{"round_seconds": "bad"})); got.RoundSeconds != defaultRoundSeconds {
		t.Fatalf("malformed round fallback = %d", got.RoundSeconds)
	}

	router := newMultiRuleRouter()
	if err := built.Register(router); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if len(router.rules) != 1 || router.accept == nil {
		t.Fatalf("rules = %+v accept=%v", router.rules, router.accept)
	}
	playRule := router.rules[0]
	if playRule.ID != "idiom.play" || playRule.Event != "message" || playRule.Permission != sdk.PermissionAll ||
		playRule.Description == "" || playRule.Pattern != playPattern {
		t.Fatalf("play rule = %+v", playRule)
	}
	playRegexp := regexp.MustCompile(playPattern)
	for _, text := range []string{"#猜成语", "/猜成语", "#表情猜成语", "#猜成语 画蛇添足", "#成语答案", "#跳过成语", "#结束猜成语", "#成语排行榜"} {
		if !playRegexp.MatchString(text) {
			t.Fatalf("play pattern should match %q", text)
		}
	}
	for _, text := range []string{"猜成语", "#猜成语 画蛇添", "#猜成语 画蛇添足啊", "#看图猜成语", "#成语答案啊"} {
		if playRegexp.MatchString(text) {
			t.Fatalf("play pattern should not match %q", text)
		}
	}
	for _, text := range []string{"画蛇添足", "一二三四"} {
		if !isFourHan(text) {
			t.Fatalf("isFourHan should match %q", text)
		}
	}
	for _, text := range []string{"画蛇添", "画蛇添足啊", "abc", "画蛇添足!", "今天 天气"} {
		if isFourHan(text) {
			t.Fatalf("isFourHan should not match %q", text)
		}
	}
}

func TestStartSessionAndDuplicatePrevention(t *testing.T) {
	env := newTestEnv(t)
	cfg := env.config(nil)
	result, err := env.play("#猜成语", cfg, testGroup, 3001)
	if err != nil || result != sdk.Stop {
		t.Fatalf("start = %v, %v", result, err)
	}
	text := env.sender.lastText()
	mustContain(t, text, "【表情猜成语】", puzzles[0].clue, "第 1 轮", "剩余 60 秒", "你的得分 0 · 本局答对 0 题", "提示："+puzzles[0].hint)
	game := env.loadedSession(testGroup, 3001)
	if game.Version != sessionVersion || game.Puzzle != 0 || game.Round != 1 || len(game.Used) != 1 || game.Used[0] != 0 {
		t.Fatalf("session after start = %+v", game)
	}
	if game.Deadline != env.now.Add(60*time.Second).UnixMilli() || game.StartedAt != env.now.UnixMilli() || game.Host != 3001 {
		t.Fatalf("session timing = %+v", game)
	}
	if len(game.Scores) != 0 || game.CorrectTotal != 0 {
		t.Fatalf("fresh session scores = %+v", game)
	}

	// A second start in the same group must not replace the active session.
	env.sender.reset()
	result, err = env.play("#表情猜成语", cfg, testGroup, 3002)
	if err != nil || result != sdk.Stop {
		t.Fatalf("duplicate start = %v, %v", result, err)
	}
	mustContain(t, env.sender.lastText(), "本局正在进行中", "第 1 轮", "剩余 60 秒", puzzles[0].clue)
	after := env.loadedSession(testGroup, 3001)
	if after.Puzzle != game.Puzzle || after.Round != game.Round || after.Deadline != game.Deadline || after.Host != game.Host {
		t.Fatalf("duplicate start replaced session: before=%+v after=%+v", game, after)
	}

	// Private chats get their own session scope.
	cfgPrivate := env.config(map[string]any{"round_seconds": 15})
	result, err = env.play("#猜成语", cfgPrivate, 0, 3001)
	if err != nil || result != sdk.Stop {
		t.Fatalf("private start = %v, %v", result, err)
	}
	mustContain(t, env.sender.lastText(), "【表情猜成语】", "剩余 15 秒")
	privateGame := env.loadedSession(0, 3001)
	if game := privateGame; game.Deadline != env.now.Add(15*time.Second).UnixMilli() || game.Round != 1 {
		t.Fatalf("private session = %+v", game)
	}
	if _, ok := env.store.raw("session:v1:9001:private:3001"); !ok {
		t.Fatal("private session key missing")
	}
}

func TestDirectAnswerStreakAndLeaderboardAccumulation(t *testing.T) {
	env := newTestEnv(t)
	cfg := env.config(nil)
	if _, err := env.play("#猜成语", cfg, testGroup, 3001); err != nil {
		t.Fatal(err)
	}
	env.sender.reset()

	// Direct four-character answer in the active group is intercepted and
	// immediately advances to an unused next puzzle with a refreshed timer.
	result, err := env.direct(puzzles[0].answer, cfg, testGroup, 3002)
	if err != nil || result != sdk.Stop {
		t.Fatalf("direct answer = %v, %v", result, err)
	}
	text := env.sender.lastText()
	mustContain(t, text, "答对啦！「"+puzzles[0].answer+"」+1 分", "进入第 2 轮", puzzles[1].clue, "第 2 轮", "剩余 60 秒", "你的得分 1")
	game := env.loadedSession(testGroup, 3001)
	if game.Round != 2 || game.Puzzle != 1 || len(game.Used) != 2 || game.Used[0] != 0 || game.Used[1] != 1 || game.CorrectTotal != 1 {
		t.Fatalf("session after direct answer = %+v", game)
	}
	if game.Scores["3002"] != 1 || game.LastAnswer != puzzles[0].answer || game.LastRound != 1 || game.LastWinner != 3002 {
		t.Fatalf("session scoring fields = %+v", game)
	}
	if game.Deadline != env.now.Add(60*time.Second).UnixMilli() {
		t.Fatalf("deadline not refreshed: %d", game.Deadline)
	}
	board := env.store.leaderboard(t, env.boardKeyFor(testGroup, 3002))
	if board.Counts["3002"] != 1 {
		t.Fatalf("leaderboard after first answer = %+v", board)
	}

	// Advance the clock, then answer with the explicit "#猜成语 <answer>" form.
	env.now = env.now.Add(45 * time.Second)
	env.sender.reset()
	result, err = env.play("#猜成语 "+puzzles[1].answer, cfg, testGroup, 3003)
	if err != nil || result != sdk.Stop {
		t.Fatalf("explicit answer = %v, %v", result, err)
	}
	mustContain(t, env.sender.lastText(), "答对啦！「"+puzzles[1].answer+"」+1 分", "进入第 3 轮", puzzles[2].clue, "剩余 60 秒", "你的得分 1")
	game = env.loadedSession(testGroup, 3001)
	if game.Round != 3 || game.Puzzle != 2 || len(game.Used) != 3 || game.CorrectTotal != 2 || game.Scores["3003"] != 1 {
		t.Fatalf("session after second answer = %+v", game)
	}
	if game.Deadline != env.now.Add(60*time.Second).UnixMilli() {
		t.Fatalf("deadline after explicit answer = %d, want %d", game.Deadline, env.now.Add(60*time.Second).UnixMilli())
	}
	// Used indices contain no duplicates.
	seen := map[int]bool{}
	for _, index := range game.Used {
		if seen[index] {
			t.Fatalf("used puzzle repeated: %v", game.Used)
		}
		seen[index] = true
	}
	board = env.store.leaderboard(t, env.boardKeyFor(testGroup, 3002))
	if board.Counts["3002"] != 1 || board.Counts["3003"] != 1 {
		t.Fatalf("leaderboard after two answers = %+v", board)
	}

	// A wrong explicit answer gets a hint and never changes state.
	env.sender.reset()
	before := env.loadedSession(testGroup, 3001)
	result, err = env.play("#猜成语 一二三四", cfg, testGroup, 3004)
	if err != nil || result != sdk.Stop {
		t.Fatalf("wrong explicit = %v, %v", result, err)
	}
	mustContain(t, env.sender.lastText(), "还差一点", puzzles[2].clue)
	afterWrong := env.loadedSession(testGroup, 3001)
	if afterWrong.Round != before.Round || afterWrong.CorrectTotal != before.CorrectTotal || afterWrong.Scores["3004"] != 0 {
		t.Fatalf("wrong answer changed state: before=%+v after=%+v", before, afterWrong)
	}

	// A wrong direct four-character chat message stays silent and untouched.
	env.sender.reset()
	result, err = env.direct("今天天气", cfg, testGroup, 3004)
	if err != nil || result != sdk.Next {
		t.Fatalf("wrong direct = %v, %v; want Next", result, err)
	}
	if len(env.sender.snapshot()) != 0 {
		t.Fatalf("wrong direct reply = %q, want silent", env.sender.texts())
	}
}

func TestExpiredSessionDoesNotInterceptAndStartsFresh(t *testing.T) {
	env := newTestEnv(t)
	cfg := env.config(map[string]any{"round_seconds": 5})
	if _, err := env.play("#猜成语", cfg, testGroup, 3001); err != nil {
		t.Fatal(err)
	}
	mustContain(t, env.sender.lastText(), "剩余 5 秒")
	env.now = env.now.Add(5 * time.Second)
	env.sender.reset()

	// Expired sessions never intercept ordinary four-character chat.
	result, err := env.direct(puzzles[0].answer, cfg, testGroup, 3002)
	if err != nil || result != sdk.Next {
		t.Fatalf("expired direct = %v, %v; want Next", result, err)
	}
	if len(env.sender.snapshot()) != 0 {
		t.Fatalf("expired direct replied: %q", env.sender.texts())
	}
	game := env.loadedSession(testGroup, 3001)
	if game.Round != 1 || len(game.Scores) != 0 {
		t.Fatalf("expired direct changed state: %+v", game)
	}

	result, err = env.play("#成语答案", cfg, testGroup, 3002)
	if err != nil || result != sdk.Stop {
		t.Fatalf("expired reveal = %v, %v", result, err)
	}
	mustContain(t, env.sender.lastText(), "当前没有进行中的猜成语局")

	// A new #猜成语 atomically replaces the expired state.
	env.sender.reset()
	if _, err := env.play("#猜成语", cfg, testGroup, 3002); err != nil {
		t.Fatal(err)
	}
	mustContain(t, env.sender.lastText(), "【表情猜成语】", "第 1 轮", "剩余 5 秒")
	fresh := env.loadedSession(testGroup, 3001)
	if fresh.Round != 1 || fresh.Puzzle != 0 || len(fresh.Used) != 1 || fresh.Deadline != env.now.Add(5*time.Second).UnixMilli() || fresh.Closed {
		t.Fatalf("fresh session after expiry = %+v", fresh)
	}
}

func TestRevealAndSkipCommands(t *testing.T) {
	env := newTestEnv(t)
	cfg := env.config(nil)
	if _, err := env.play("#猜成语", cfg, testGroup, 3001); err != nil {
		t.Fatal(err)
	}
	env.sender.reset()
	result, err := env.play("#成语答案", cfg, testGroup, 3002)
	if err != nil || result != sdk.Stop {
		t.Fatalf("reveal = %v, %v", result, err)
	}
	mustContain(t, env.sender.lastText(), "成语答案", "第 1 轮", "画蛇添足", puzzles[0].clue, "多此一举", "剩余 60 秒")
	game := env.loadedSession(testGroup, 3001)
	if game.Round != 1 || len(game.Scores) != 0 || game.Skipped != 0 {
		t.Fatalf("reveal mutated session: %+v", game)
	}

	env.sender.reset()
	result, err = env.play("#跳过成语", cfg, testGroup, 3002)
	if err != nil || result != sdk.Stop {
		t.Fatalf("skip = %v, %v", result, err)
	}
	text := env.sender.lastText()
	mustContain(t, text, "已跳过：答案「画蛇添足」", "多此一举", "进入第 2 轮", puzzles[1].clue, "第 2 轮")
	game = env.loadedSession(testGroup, 3001)
	if game.Round != 2 || game.Puzzle != 1 || game.Skipped != 1 || game.CorrectTotal != 0 || len(game.Scores) != 0 {
		t.Fatalf("session after skip = %+v", game)
	}
	if len(game.Used) != 2 || game.Used[1] != 1 || game.LastAnswer != "画蛇添足" || game.LastRound != 1 || game.LastWinner != 0 {
		t.Fatalf("skip tracking = %+v", game)
	}
	if _, ok := env.store.raw(env.boardKeyFor(testGroup, 3002)); ok {
		t.Fatal("skip unexpectedly created a leaderboard entry")
	}
}

func TestEndSessionSettlement(t *testing.T) {
	env := newTestEnv(t)
	cfg := env.config(nil)
	if _, err := env.play("#猜成语", cfg, testGroup, 3001); err != nil {
		t.Fatal(err)
	}
	if _, err := env.direct(puzzles[0].answer, cfg, testGroup, 3002); err != nil {
		t.Fatal(err)
	}
	env.now = env.now.Add(15 * time.Second)
	if _, err := env.direct(puzzles[1].answer, cfg, testGroup, 3003); err != nil {
		t.Fatal(err)
	}
	env.sender.reset()
	result, err := env.play("#结束猜成语", cfg, testGroup, 3004)
	if err != nil || result != sdk.Stop {
		t.Fatalf("end = %v, %v", result, err)
	}
	text := env.sender.lastText()
	mustContain(t, text, "【本局战绩结算】", "答对 2 题", "跳过 0 题", "参与 2 人", "用时 15 秒",
		"1. 用户3002 · 1 次", "2. 用户3003 · 1 次")
	game := env.loadedSession(testGroup, 3001)
	if !game.Closed {
		t.Fatalf("session not closed after end: %+v", game)
	}
	// Ending when no session exists guides the user.
	env.sender.reset()
	if _, err := env.play("#结束猜成语", cfg, 7999, 9999); err != nil {
		t.Fatal(err)
	}
	// Different group has no session.
	mustContain(t, env.sender.lastText(), "当前没有进行中的猜成语局")

	// Closed sessions can be replaced by a fresh #猜成语 start.
	env.sender.reset()
	if _, err := env.play("#猜成语", cfg, testGroup, 3010); err != nil {
		t.Fatal(err)
	}
	fresh := env.loadedSession(testGroup, 3001)
	if fresh.Closed || fresh.Round != 1 || fresh.CorrectTotal != 0 || len(fresh.Scores) != 0 {
		t.Fatalf("fresh session after closed = %+v", fresh)
	}
}

func TestLeaderboardRankingAndTopTen(t *testing.T) {
	env := newTestEnv(t)
	cfg := env.config(nil)

	runSession := func(answers []struct {
		user int64
		idx  int
	}) {
		t.Helper()
		if _, err := env.play("#猜成语", cfg, testGroup, 3001); err != nil {
			t.Fatal(err)
		}
		for _, answer := range answers {
			if _, err := env.direct(puzzles[answer.idx].answer, cfg, testGroup, answer.user); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := env.play("#结束猜成语", cfg, testGroup, 3001); err != nil {
			t.Fatal(err)
		}
	}
	runSession([]struct {
		user int64
		idx  int
	}{{3002, 0}})
	runSession([]struct {
		user int64
		idx  int
	}{{3003, 0}, {3003, 1}})

	env.sender.reset()
	result, err := env.play("#成语排行榜", cfg, testGroup, 3002)
	if err != nil || result != sdk.Stop {
		t.Fatalf("leaderboard = %v, %v", result, err)
	}
	text := env.sender.lastText()
	mustContain(t, text, "【成语排行榜】", "本群累计答对次数 Top 10",
		"1. 用户3003 · 2 次", "2. 用户3002 · 1 次")
	if strings.Index(text, "用户3003") > strings.Index(text, "用户3002") {
		t.Fatalf("leaderboard order wrong:\n%s", text)
	}

	// The stored board is capped to top 10 with deterministic tie ordering.
	counts := map[string]int{}
	for index := 1; index <= 12; index++ {
		counts[fmt.Sprintf("%d", 4000+index)] = index
	}
	counts["88888"] = 12 // tie with 4012; lower user id wins
	env.store.putJSON(t, env.boardKeyFor(testGroup, 3002), leaderboard{Version: boardVersion, Counts: counts})
	env.sender.reset()
	if _, err := env.play("#成语排行榜", cfg, testGroup, 3002); err != nil {
		t.Fatal(err)
	}
	ranked := env.sender.lastText()
	mustContain(t, ranked, "1. 用户4012 · 12 次", "2. 用户88***88 · 12 次", "10. 用户4004 · 4 次")
	if strings.Contains(ranked, "用户4001") || strings.Contains(ranked, "用户4002") || strings.Contains(ranked, "用户4003") {
		t.Fatalf("leaderboard leaked entries outside top 10:\n%s", ranked)
	}
	if count := strings.Count(ranked, " 次"); count != 10 {
		t.Fatalf("leaderboard rows = %d, want 10:\n%s", count, ranked)
	}

	// Empty leaderboard yields a friendly hint.
	env.sender.reset()
	if _, err := env.play("#成语排行榜", cfg, 8888, 3001); err != nil {
		t.Fatal(err)
	}
	mustContain(t, env.sender.lastText(), "【成语排行榜】", "暂无记录")

	// Private chats are per-user conversations, so a private player has
	// their own session and leaderboard scope.
	env.sender.reset()
	if _, err := env.play("#猜成语", cfg, 0, 3002); err != nil {
		t.Fatal(err)
	}
	if _, err := env.direct(puzzles[0].answer, cfg, 0, 3002); err != nil {
		t.Fatal(err)
	}
	env.sender.reset()
	if _, err := env.play("#成语排行榜", cfg, 0, 3002); err != nil {
		t.Fatal(err)
	}
	mustContain(t, env.sender.lastText(), "私聊累计答对次数 Top 10", "1. 用户3002 · 1 次")
}

func TestConcurrentStartAndAnswerCAS(t *testing.T) {
	t.Run("concurrent start keeps one session", func(t *testing.T) {
		env := newTestEnv(t).withRandom(nil)
		cfg := env.config(nil)
		const workers = 10
		var wg sync.WaitGroup
		errs := make(chan error, workers)
		start := make(chan struct{})
		for index := 0; index < workers; index++ {
			wg.Add(1)
			go func(offset int) {
				defer wg.Done()
				<-start
				ctx := env.contextFor("#猜成语", cfg, testGroup, int64(3001+offset))
				if _, err := env.call("idiom.play", ctx); err != nil {
					errs <- err
				}
			}(index)
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("concurrent start error: %v", err)
		}
		texts := env.sender.texts()
		if len(texts) != workers {
			t.Fatalf("start replies = %d, want %d", len(texts), workers)
		}
		inProgress, started := 0, 0
		for _, text := range texts {
			if strings.Contains(text, "本局正在进行中") {
				inProgress++
			} else if strings.Contains(text, "【表情猜成语】") {
				started++
			}
		}
		if started != 1 || inProgress != workers-1 {
			t.Fatalf("started=%d inProgress=%d texts=%q", started, inProgress, texts)
		}
		game := env.loadedSession(testGroup, 3001)
		if game.Round != 1 || len(game.Used) != 1 || game.Closed {
			t.Fatalf("concurrent session = %+v", game)
		}
	})

	t.Run("concurrent answers score once", func(t *testing.T) {
		env := newTestEnv(t).withRandom(nil)
		cfg := env.config(nil)
		if _, err := env.play("#猜成语", cfg, testGroup, 3001); err != nil {
			t.Fatal(err)
		}
		game := env.loadedSession(testGroup, 3001)
		answer := puzzles[game.Puzzle].answer
		env.sender.reset()
		const workers = 20
		var wg sync.WaitGroup
		errs := make(chan error, workers)
		start := make(chan struct{})
		for index := 0; index < workers; index++ {
			wg.Add(1)
			go func(offset int) {
				defer wg.Done()
				<-start
				ctx := env.contextFor(answer, cfg, testGroup, int64(100+offset))
				if _, err := env.acceptCall(ctx); err != nil {
					errs <- err
				}
			}(index)
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("concurrent answer error: %v", err)
		}
		if messages := len(env.sender.snapshot()); messages != 1 {
			t.Fatalf("concurrent answer replies = %d, want exactly 1: %q", messages, env.sender.texts())
		}
		final := env.loadedSession(testGroup, 3001)
		totalScore := 0
		for _, score := range final.Scores {
			totalScore += score
		}
		if final.CorrectTotal != 1 || totalScore != 1 || final.Round != 2 {
			t.Fatalf("concurrent answer final session = %+v totalScore=%d", final, totalScore)
		}
		board := env.store.leaderboard(t, env.boardKeyFor(testGroup, 3001))
		boardTotal := 0
		for _, score := range board.Counts {
			boardTotal += score
		}
		if boardTotal != 1 {
			t.Fatalf("leaderboard total after concurrent answers = %d, want 1: %+v", boardTotal, board)
		}
	})

	t.Run("single answer retries CAS conflict", func(t *testing.T) {
		env := newTestEnv(t)
		cfg := env.config(nil)
		if _, err := env.play("#猜成语", cfg, testGroup, 3001); err != nil {
			t.Fatal(err)
		}
		env.store.failCAS = 1
		result, err := env.direct(puzzles[0].answer, cfg, testGroup, 3002)
		if err != nil || result != sdk.Stop {
			t.Fatalf("retry answer = %v, %v", result, err)
		}
		if env.store.failCAS != 0 {
			t.Fatalf("forced CAS conflict was not consumed: %d", env.store.failCAS)
		}
		game := env.loadedSession(testGroup, 3001)
		if game.CorrectTotal != 1 || game.Scores["3002"] != 1 || game.Round != 2 {
			t.Fatalf("retry answer state = %+v", game)
		}
	})
}

func TestGatesAndGracefulFailures(t *testing.T) {
	env := newTestEnv(t)
	cfg := env.config(nil)

	// Disabled plugin is fully silent and never touches the store.
	result, err := env.play("#猜成语", env.config(map[string]any{"enabled": false}), testGroup, 3001)
	if err != nil || result != sdk.Next || len(env.sender.snapshot()) != 0 || env.store.gets != 0 {
		t.Fatalf("disabled play = %v, %v gets=%d", result, err, env.store.gets)
	}
	result, err = env.direct("画蛇添足", env.config(map[string]any{"enabled": false}), testGroup, 3001)
	if err != nil || result != sdk.Next || len(env.sender.snapshot()) != 0 {
		t.Fatalf("disabled direct = %v, %v", result, err)
	}

	// Self messages are ignored.
	selfCtx := env.contextFor("#猜成语", cfg, testGroup, testAccount)
	selfCtx.Event.UserID = testAccount
	if result, err := env.call("idiom.play", selfCtx); err != nil || result != sdk.Next {
		t.Fatalf("self message = %v, %v", result, err)
	}

	// Higher-priority claims yield.
	claimed := env.contextFor("#猜成语", cfg, testGroup, 3001)
	claimed.Commands = highArbiter{}
	if result, err := env.call("idiom.play", claimed); err != nil || result != sdk.Next {
		t.Fatalf("claimed play = %v, %v", result, err)
	}
	claimedDirect := env.contextFor("画蛇添足", cfg, testGroup, 3001)
	claimedDirect.Commands = highArbiter{}
	if result, err := env.acceptCall(claimedDirect); err != nil || result != sdk.Next {
		t.Fatalf("claimed direct = %v, %v", result, err)
	}

	// Nil context/event yield Next.
	if result, err := env.call("idiom.play", &sdk.Context{Config: cfg}); err != nil || result != sdk.Next {
		t.Fatalf("nil context = %v, %v", result, err)
	}

	// Missing storage: explicit commands guide, direct stays silent.
	noStore := env.contextFor("#猜成语", cfg, testGroup, 3001)
	noStore.Store = nil
	if result, err := env.call("idiom.play", noStore); err != nil || result != sdk.Stop {
		t.Fatalf("nil store play = %v, %v", result, err)
	}
	mustContain(t, env.sender.lastText(), "猜成语存储暂不可用")
	env.sender.reset()
	directNoStore := env.contextFor("画蛇添足", cfg, testGroup, 3001)
	directNoStore.Store = nil
	if result, err := env.acceptCall(directNoStore); err != nil || result != sdk.Next {
		t.Fatalf("nil store direct = %v, %v", result, err)
	}
	if len(env.sender.snapshot()) != 0 {
		t.Fatal("nil store direct replied")
	}

	// Corrupt session is refused and never overwritten.
	corruptKey := env.sessionKeyFor(7002, 3001)
	corrupt := []byte("{not-json")
	if err := env.store.Set(context.Background(), corruptKey, corrupt, 0); err != nil {
		t.Fatal(err)
	}
	env.sender.reset()
	if result, err := env.play("#猜成语", cfg, 7002, 3001); err != nil || result != sdk.Stop {
		t.Fatalf("corrupt session = %v, %v", result, err)
	}
	mustContain(t, env.sender.lastText(), "这道题暂时读不到")
	if raw, _ := env.store.raw(corruptKey); string(raw) != string(corrupt) {
		t.Fatalf("corrupt session overwritten: %q", raw)
	}
	env.sender.reset()
	if result, err := env.direct("画蛇添足", cfg, 7002, 3001); err != nil || result != sdk.Next || len(env.sender.snapshot()) != 0 {
		t.Fatalf("corrupt direct = %v, %v msgs=%d", result, err, len(env.sender.snapshot()))
	}

	// Corrupt leaderboard reports a safe message.
	boardKeyCorrupt := env.boardKeyFor(7003, 3001)
	if err := env.store.Set(context.Background(), boardKeyCorrupt, []byte("broken"), 0); err != nil {
		t.Fatal(err)
	}
	env.sender.reset()
	if result, err := env.play("#成语排行榜", cfg, 7003, 3001); err != nil || result != sdk.Stop {
		t.Fatalf("corrupt board = %v, %v", result, err)
	}
	mustContain(t, env.sender.lastText(), "排行榜数据暂时读不到")

	// Reply failures propagate.
	if _, err := env.play("#猜成语", cfg, 7004, 3001); err != nil {
		t.Fatal(err)
	}
	env.sender.fail = errors.New("send failed")
	result, err = env.play("#成语答案", cfg, 7004, 3001)
	if err == nil || result != sdk.Stop {
		t.Fatalf("send failure = %v, %v", result, err)
	}
}

func TestSortedScoresAndHelpers(t *testing.T) {
	entries := sortedScores(map[string]int{"3003": 2, "3002": 2, "3001": 5, "bad": 9, "0": 1}, 10, 160)
	if len(entries) != 3 || entries[0].UserID != 3001 || entries[1].UserID != 3002 || entries[2].UserID != 3003 {
		t.Fatalf("sorted entries = %+v", entries)
	}
	if entries[0].Bar != 160 || entries[1].Bar != 64 || entries[2].Bar != 64 {
		t.Fatalf("bar widths = %+v", entries)
	}
	if maskUserID(123456789) != "用户12***89" || maskUserID(1234) != "用户1234" || maskUserID(0) != "未知玩家" {
		t.Fatalf("maskUserID = %q %q %q", maskUserID(123456789), maskUserID(1234), maskUserID(0))
	}
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, loc)
	if got := remainingSeconds(now, now.Add(60*time.Second).UnixMilli()); got != 60 {
		t.Fatalf("remaining 60s = %d", got)
	}
	if got := remainingSeconds(now, now.Add(30*time.Second+200*time.Millisecond).UnixMilli()); got != 31 {
		t.Fatalf("remaining ceil = %d, want 31", got)
	}
	if got := remainingSeconds(now, now.Add(-time.Second).UnixMilli()); got != 0 {
		t.Fatalf("expired remaining = %d, want 0", got)
	}

	// choosePuzzle never repeats until the whole bank is exhausted.
	rng := newScripted(0)
	used := []int{}
	seen := map[int]bool{}
	for index := 0; index < len(puzzles); index++ {
		var picked int
		picked, used = choosePuzzle(rng, used)
		if seen[picked] {
			t.Fatalf("choosePuzzle repeated %d before bank exhaustion", picked)
		}
		seen[picked] = true
	}
	if len(used) != len(puzzles) {
		t.Fatalf("used length = %d, want %d", len(used), len(puzzles))
	}
	picked, resetUsed := choosePuzzle(rng, used)
	if len(resetUsed) != 1 || resetUsed[0] != picked {
		t.Fatalf("choosePuzzle after exhaustion = %d, %+v", picked, resetUsed)
	}
}
