package gachasim

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestDescriptorSchemaAndRegister(t *testing.T) {
	built := New()
	descriptor := built.Descriptor()
	if descriptor.ID != PluginID || descriptor.Version != Version || descriptor.Priority != Priority {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	if len(descriptor.Events) != 1 || descriptor.Events[0] != "message" {
		t.Fatalf("events = %v", descriptor.Events)
	}
	caps := map[sdk.Capability]bool{}
	for _, capability := range descriptor.Capabilities {
		caps[capability] = true
	}
	if len(descriptor.Capabilities) != 3 || !caps[sdk.CapabilityMessages] || !caps[sdk.CapabilityRender] || !caps[sdk.CapabilityStorage] {
		t.Fatalf("capabilities = %v, want messages/render/storage", descriptor.Capabilities)
	}
	provider, ok := built.(sdk.ConfigSchemaProvider)
	if !ok {
		t.Fatal("plugin does not implement ConfigSchemaProvider")
	}
	schema := provider.ConfigSchema()
	if err := schema.Validate(); err != nil {
		t.Fatalf("schema invalid: %v", err)
	}
	if len(schema.Fields) != 15 {
		t.Fatalf("schema fields = %d, want 15", len(schema.Fields))
	}
	wantKeys := map[string]sdk.ConfigFieldKind{
		"enabled": sdk.ConfigFieldBool, "use_picture": sdk.ConfigFieldBool,
		"up5_role_banner1": sdk.ConfigFieldList, "up5_role_banner2": sdk.ConfigFieldList,
		"up4_role": sdk.ConfigFieldList, "up5_weapon": sdk.ConfigFieldList, "up4_weapon": sdk.ConfigFieldList,
		"standard5_role": sdk.ConfigFieldList, "standard5_weapon": sdk.ConfigFieldList,
		"standard4_role": sdk.ConfigFieldList, "standard4_weapon": sdk.ConfigFieldList,
		"standard3_weapon": sdk.ConfigFieldList,
		"daily_pink":       sdk.ConfigFieldInt, "daily_blue": sdk.ConfigFieldInt,
		"weekly_second_five_bonus": sdk.ConfigFieldBool,
	}
	for _, field := range schema.Fields {
		kind, exists := wantKeys[field.Key]
		if !exists || field.Kind != kind || field.Title == "" || field.Description == "" {
			t.Fatalf("unexpected schema field %+v", field)
		}
		delete(wantKeys, field.Key)
		if field.Kind == sdk.ConfigFieldList {
			list, ok := field.Default.([]string)
			if !ok || len(list) == 0 {
				t.Fatalf("%s default list = %#v, want non-empty plain text list", field.Key, field.Default)
			}
			for _, name := range list {
				if strings.ContainsAny(name, "<>/\\") {
					t.Fatalf("%s default contains suspicious name %q", field.Key, name)
				}
			}
		}
	}
	if len(wantKeys) != 0 {
		t.Fatalf("missing schema keys: %v", wantKeys)
	}

	router := newMultiRuleRouter()
	if err := built.Register(router); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if len(router.rules) != 5 {
		t.Fatalf("rules = %d, want 5", len(router.rules))
	}
	ruleByID := map[string]sdk.Rule{}
	for _, rule := range router.rules {
		ruleByID[rule.ID] = rule
		if rule.Event != "message" || rule.Permission != sdk.PermissionAll || rule.Description == "" {
			t.Fatalf("rule = %+v", rule)
		}
		if _, err := regexp.Compile(rule.Pattern); err != nil {
			t.Fatalf("pattern %q invalid: %v", rule.Pattern, err)
		}
	}
	matchCases := []struct {
		id      string
		pattern string
		yes     []string
		no      []string
	}{
		{"gachasim.single", singlePattern,
			[]string{"#单抽", "#单抽 武器池", "#单抽常驻", "#单抽 2"},
			[]string{"单抽", "#单抽 1", "#单抽 3", "abc#单抽", "#单抽 武器池 额外"}},
		{"gachasim.ten", tenPattern,
			[]string{"#十连", "#十连 武器池", "#十连常驻", "#十连 2"},
			[]string{"十连", "#十连 20", "请十连", "#十连 3"}},
		{"gachasim.epitomized", epitomizedPattern,
			[]string{"#定轨", "#定轨 1", "#定轨 2", "#定轨 取消"},
			[]string{"定轨", "#定轨 3", "#定轨 定轨"}},
		{"gachasim.status", statusPattern,
			[]string{"#抽卡保底", "#我的抽卡"},
			[]string{"抽卡保底", "#我的抽卡记录", "#保底"}},
		{"gachasim.coin", coinPattern,
			[]string{"#我的纠缠之缘", "#领取纠缠之缘"},
			[]string{"我的纠缠之缘", "#我的相遇之缘", "#领取蓝球"}},
	}
	for _, testCase := range matchCases {
		rule, exists := ruleByID[testCase.id]
		if !exists || rule.Pattern != testCase.pattern {
			t.Fatalf("rule %s = %+v", testCase.id, rule)
		}
		compiled := regexp.MustCompile(rule.Pattern)
		for _, text := range testCase.yes {
			if !compiled.MatchString(text) {
				t.Fatalf("%s pattern should match %q", testCase.id, text)
			}
		}
		for _, text := range testCase.no {
			if compiled.MatchString(text) {
				t.Fatalf("%s pattern should not match %q", testCase.id, text)
			}
		}
	}
}

func TestConfigParsingAndNormalization(t *testing.T) {
	defaults := configFor(nil)
	if !defaults.Enabled || !defaults.UsePicture || !defaults.WeeklySecondFiveBonus {
		t.Fatalf("default switches = %+v", defaults)
	}
	if defaults.DailyPink != defaultDailyPink || defaults.DailyBlue != defaultDailyBlue ||
		len(defaults.Up5RoleBanner1) == 0 || len(defaults.Up5Weapon) < 2 || len(defaults.Standard3Weapon) == 0 {
		t.Fatalf("default config = %+v", defaults)
	}

	cfg := configFor(configWith(map[string]any{
		"enabled":                  false,
		"use_picture":              false,
		"weekly_second_five_bonus": false,
		"daily_pink":               -3,
		"daily_blue":               999999,
		"up5_role_banner1":         []string{"  甲  ", "甲", "", " 乙 "},
		"up5_role_banner2":         "malformed",
		"up4_role":                 []string{},
	}))
	if cfg.Enabled || cfg.UsePicture || cfg.WeeklySecondFiveBonus {
		t.Fatalf("override switches = %+v", cfg)
	}
	if cfg.DailyPink != 0 || cfg.DailyBlue != maxDailyQuota {
		t.Fatalf("quota clamps = pink %d blue %d", cfg.DailyPink, cfg.DailyBlue)
	}
	if len(cfg.Up5RoleBanner1) != 2 || cfg.Up5RoleBanner1[0] != "甲" || cfg.Up5RoleBanner1[1] != "乙" {
		t.Fatalf("normalized list = %#v", cfg.Up5RoleBanner1)
	}
	if len(cfg.Up5RoleBanner2) != len(defaultUp5RoleBanner2) || cfg.Up5RoleBanner2[0] != defaultUp5RoleBanner2[0] {
		t.Fatalf("malformed list did not fall back: %#v", cfg.Up5RoleBanner2)
	}
	if len(cfg.Up4Role) != len(defaultUp4Role) {
		t.Fatalf("empty list did not fall back: %#v", cfg.Up4Role)
	}
}

func TestSingleAndTenPullCommandsShareState(t *testing.T) {
	env := newTestEnv(t)
	cfg := env.config(nil)
	env.rng.reset(9999) // misses 5-star and 4-star rolls except guarantees

	result, err := env.call("gachasim.single", env.contextFor("#单抽", cfg, 7001, 3001))
	if err != nil || result != sdk.Stop {
		t.Fatalf("single = %v, %v", result, err)
	}
	text := env.sender.lastText()
	mustContain(t, text, "【单抽 · 角色活动祈愿 · 1 期】", "★★★", "本次结果：五星 0 · 四星 0 · 三星 1", "五星垫抽 1 / 90", "纠缠之缘（粉球）99")
	state := env.store.state(t, env.stateKey(7001, 3001))
	if state.Today.Pulls != 1 || state.Week.Pulls != 1 || state.Role.Pity5 != 1 || state.Role.Pity4 != 1 || state.Pink != 99 {
		t.Fatalf("state after single = %+v", state)
	}

	// Banner 2 shares the same character event pity/guarantee state.
	env.sender.reset()
	result, err = env.call("gachasim.single", env.contextFor("#单抽 2", cfg, 7001, 3001))
	if err != nil || result != sdk.Stop {
		t.Fatalf("single banner2 = %v, %v", result, err)
	}
	mustContain(t, env.sender.lastText(), "【单抽 · 角色活动祈愿 · 2 期】")
	state = env.store.state(t, env.stateKey(7001, 3001))
	if state.Role.Pity5 != 2 || state.Today.Pulls != 2 || state.Pink != 98 {
		t.Fatalf("state after banner2 = %+v", state)
	}

	// Ten-pull on the standard banner consumes blue currency, not pink.
	env.sender.reset()
	result, err = env.call("gachasim.ten", env.contextFor("#十连 常驻", cfg, 0, 3002))
	if err != nil || result != sdk.Stop {
		t.Fatalf("ten standard = %v, %v", result, err)
	}
	mustContain(t, env.sender.lastText(), "【十连 · 常驻祈愿】", "本次结果：五星 0 · 四星 1 · 三星 9", "四星垫抽 0 / 10", "相遇之缘（蓝球）90")
	standardState := env.store.state(t, env.stateKey(0, 3002))
	if standardState.Blue != 90 || standardState.Pink != 100 || standardState.Standard.Pity5 != 10 || standardState.Standard.Pity4 != 0 || standardState.Today.Pulls != 10 {
		t.Fatalf("standard state = %+v", standardState)
	}

	// Ten-pull on the role banner costs 10 pink and yields 10 results.
	env.sender.reset()
	result, err = env.call("gachasim.ten", env.contextFor("#十连", cfg, 0, 3003))
	if err != nil || result != sdk.Stop {
		t.Fatalf("ten role = %v, %v", result, err)
	}
	mustContain(t, env.sender.lastText(), "【十连 · 角色活动祈愿 · 1 期】", "本次结果：五星 0 · 四星 1 · 三星 9")
	tenState := env.store.state(t, env.stateKey(0, 3003))
	if tenState.Pink != 90 || tenState.Today.Pulls != 10 || tenState.Role.Pity5 != 10 {
		t.Fatalf("ten state = %+v", tenState)
	}
}

func TestInsufficientCurrencyDoesNotDraw(t *testing.T) {
	env := newTestEnv(t)
	cfg := env.config(map[string]any{"daily_pink": 5, "daily_blue": 0})
	env.rng.reset(9999)

	result, err := env.call("gachasim.ten", env.contextFor("#十连", cfg, 0, 3001))
	if err != nil || result != sdk.Stop {
		t.Fatalf("ten insufficient = %v, %v", result, err)
	}
	mustContain(t, env.sender.lastText(), "纠缠之缘不足：本次需要 10 个，当前剩余 5 个")
	if requests := env.renderer.snapshot(); len(requests) != 0 {
		t.Fatalf("insufficient draw rendered %d cards", len(requests))
	}
	state := env.store.state(t, env.stateKey(0, 3001))
	if state.Today.Pulls != 0 || state.Week.Pulls != 0 || state.Pink != 5 || state.Role.Pity5 != 0 {
		t.Fatalf("insufficient draw changed state: %+v", state)
	}

	env.sender.reset()
	result, err = env.call("gachasim.single", env.contextFor("#单抽 常驻", cfg, 0, 3001))
	if err != nil || result != sdk.Stop {
		t.Fatalf("standard insufficient = %v, %v", result, err)
	}
	mustContain(t, env.sender.lastText(), "相遇之缘不足：本次需要 1 个，当前剩余 0 个")
}

func TestDailyCutoffResetAndCoinClaim(t *testing.T) {
	env := newTestEnv(t)
	cfg := env.config(map[string]any{"daily_pink": 10, "daily_blue": 10})
	loc := env.loc
	env.now = time.Date(2026, 12, 17, 3, 59, 0, 0, loc)
	env.rng.reset(9999)

	result, err := env.call("gachasim.coin", env.contextFor("#我的纠缠之缘", cfg, 0, 3001))
	if err != nil || result != sdk.Stop {
		t.Fatalf("coin = %v, %v", result, err)
	}
	mustContain(t, env.sender.lastText(), "今日已自动领取", "纠缠之缘（粉球）10 个", "相遇之缘（蓝球）10 个")
	state := env.store.state(t, env.stateKey(0, 3001))
	if state.Pink != 10 || state.Blue != 10 || state.CoinDay != "2026-12-16" {
		t.Fatalf("state after first claim = %+v", state)
	}

	env.sender.reset()
	if _, err := env.call("gachasim.coin", env.contextFor("#领取纠缠之缘", cfg, 0, 3001)); err != nil {
		t.Fatal(err)
	}
	mustContain(t, env.sender.lastText(), "剩余 10 个")

	// Draw a ten-pull before the 04:00 cutoff; today stats belong to 12-16.
	env.sender.reset()
	if _, err := env.call("gachasim.ten", env.contextFor("#十连", cfg, 0, 3001)); err != nil {
		t.Fatal(err)
	}
	state = env.store.state(t, env.stateKey(0, 3001))
	if state.Pink != 0 || state.Today.Pulls != 10 || state.Week.Pulls != 10 {
		t.Fatalf("state after ten-pull = %+v", state)
	}

	// Cross 04:00: daily quota and today stats reset; week stats survive.
	env.now = time.Date(2026, 12, 17, 4, 0, 0, 0, loc)
	env.sender.reset()
	if _, err := env.call("gachasim.coin", env.contextFor("#领取纠缠之缘", cfg, 0, 3001)); err != nil {
		t.Fatal(err)
	}
	mustContain(t, env.sender.lastText(), "今日已自动领取", "纠缠之缘（粉球）10 个", "相遇之缘（蓝球）10 个")
	state = env.store.state(t, env.stateKey(0, 3001))
	if state.Pink != 10 || state.Blue != 10 || state.CoinDay != "2026-12-17" {
		t.Fatalf("state after 04:00 claim = %+v", state)
	}
	if state.Today.Pulls != 0 || state.Today.FiveCount != 0 || state.Week.Pulls != 10 {
		t.Fatalf("day/week reset mismatch: today=%+v week=%+v", state.Today, state.Week)
	}

	// Standard single draws use blue currency.
	state.Pink = 10
	state.Blue = 10
	env.store.putState(t, env.stateKey(0, 3001), state)
	env.rng.reset(9999)
	if _, err := env.call("gachasim.single", env.contextFor("#单抽 常驻", cfg, 0, 3001)); err != nil {
		t.Fatal(err)
	}
	state = env.store.state(t, env.stateKey(0, 3001))
	if state.Pink != 10 || state.Blue != 9 {
		t.Fatalf("standard currency mismatch: pink=%d blue=%d", state.Pink, state.Blue)
	}

	// Monday 04:00 resets the weekly stats as well.
	env.now = time.Date(2026, 12, 20, 23, 0, 0, 0, loc) // Sunday
	env.store.data = make(map[string][]byte)
	env.rng.reset(9999)
	if _, err := env.call("gachasim.single", env.contextFor("#单抽", cfg, 0, 3001)); err != nil {
		t.Fatal(err)
	}
	beforeMonday := env.store.state(t, env.stateKey(0, 3001))
	if beforeMonday.Week.Pulls != 1 || beforeMonday.Today.Pulls != 1 {
		t.Fatalf("Sunday state = %+v / %+v", beforeMonday.Today, beforeMonday.Week)
	}
	env.now = time.Date(2026, 12, 21, 4, 0, 0, 0, loc) // Monday 04:00
	env.sender.reset()
	if _, err := env.call("gachasim.status", env.contextFor("#我的抽卡", cfg, 0, 3001)); err != nil {
		t.Fatal(err)
	}
	afterMonday := env.store.state(t, env.stateKey(0, 3001))
	if afterMonday.Week.Pulls != 0 || afterMonday.Today.Pulls != 0 {
		t.Fatalf("Monday 04:00 state did not reset: today=%+v week=%+v", afterMonday.Today, afterMonday.Week)
	}
}

func TestStatusTextShowsPityGuaranteeFateAndStats(t *testing.T) {
	env := newTestEnv(t)
	cfg := env.config(nil)
	now := env.now
	dayKey, weekKey := timeKeys(now, env.loc)
	seeded := userState{
		Version: stateVersion, DayKey: dayKey, WeekKey: weekKey, CoinDay: dayKey,
		Pink: 7, Blue: 3,
		Role:     poolState{Pity5: 73, Pity4: 9, Guarantee5: true, Guarantee4: true},
		Weapon:   poolState{Pity5: 61, Pity4: 3, Guarantee5: true, EpitomizedTarget: 2, FatePoints: 2},
		Standard: poolState{Pity5: 12, Pity4: 1},
		Today: periodStats{Pulls: 20, FiveCount: 2, FiveStars: []fiveStarRecord{
			{Name: "测试五星A", Pool: "角色池 1 期", Pity: 90, IsUp: true, IsBigGuarantee: true},
			{Name: "测试五星B", Pool: "武器池", Pity: 80, IsUp: true, IsEpitomized: true},
		}},
		Week: periodStats{Pulls: 50, FiveCount: 3, FiveStars: []fiveStarRecord{{Name: "本周金", Pool: "角色池 2 期", Pity: 30, IsUp: true}}},
	}
	env.store.putState(t, env.stateKey(0, 3001), seeded)

	result, err := env.call("gachasim.status", env.contextFor("#抽卡保底", cfg, 0, 3001))
	if err != nil || result != sdk.Stop {
		t.Fatalf("status = %v, %v", result, err)
	}
	text := env.sender.lastText()
	mustContain(t, text,
		"【抽卡保底一览】",
		"角色活动祈愿（1/2 期共享保底）", "五星 73 / 90", "五星大保底 · 四星大保底", "四星 9 / 10",
		"武器活动祈愿", "五星 61 / 80", "定轨：鹤鸣余音", "命定值 2/2",
		"常驻祈愿", "五星 12 / 90", "常驻池无 UP 保底",
		"今日 20 抽 · 五星 2 个", "测试五星A（90抽·UP·大保底）", "测试五星B（80抽·UP·定轨）",
		"本周 50 抽 · 五星 3 个", "本周金（30抽·UP）",
		"纠缠之缘（粉球）7", "相遇之缘（蓝球）3",
	)
}

func TestEpitomizedCommandCycleAndReset(t *testing.T) {
	env := newTestEnv(t)
	cfg := env.config(nil)

	if _, err := env.call("gachasim.epitomized", env.contextFor("#定轨", cfg, 0, 3001)); err != nil {
		t.Fatal(err)
	}
	mustContain(t, env.sender.lastText(), "当前武器池定轨：未定轨", "命定值 0/2", "1. 静水流涌之辉", "2. 鹤鸣余音", "用法：#定轨 1")

	env.sender.reset()
	if _, err := env.call("gachasim.epitomized", env.contextFor("#定轨 1", cfg, 0, 3001)); err != nil {
		t.Fatal(err)
	}
	mustContain(t, env.sender.lastText(), "已定轨：静水流涌之辉", "命定值已重置为 0/2")
	state := env.store.state(t, env.stateKey(0, 3001))
	if state.Weapon.EpitomizedTarget != 1 || state.Weapon.FatePoints != 0 {
		t.Fatalf("state after 定轨 1 = %+v", state.Weapon)
	}

	state.Weapon.FatePoints = 2
	env.store.putState(t, env.stateKey(0, 3001), state)
	env.sender.reset()
	if _, err := env.call("gachasim.epitomized", env.contextFor("#定轨", cfg, 0, 3001)); err != nil {
		t.Fatal(err)
	}
	mustContain(t, env.sender.lastText(), "当前武器池定轨：静水流涌之辉", "命定值 2/2", "[√] 1. 静水流涌之辉")

	env.sender.reset()
	if _, err := env.call("gachasim.epitomized", env.contextFor("#定轨 2", cfg, 0, 3001)); err != nil {
		t.Fatal(err)
	}
	mustContain(t, env.sender.lastText(), "已定轨：鹤鸣余音", "命定值已重置为 0/2")
	state = env.store.state(t, env.stateKey(0, 3001))
	if state.Weapon.EpitomizedTarget != 2 || state.Weapon.FatePoints != 0 {
		t.Fatalf("state after switching target = %+v", state.Weapon)
	}

	// Re-selecting the same target keeps fate points.
	state.Weapon.FatePoints = 1
	env.store.putState(t, env.stateKey(0, 3001), state)
	env.sender.reset()
	if _, err := env.call("gachasim.epitomized", env.contextFor("#定轨 2", cfg, 0, 3001)); err != nil {
		t.Fatal(err)
	}
	mustContain(t, env.sender.lastText(), "当前已定轨：鹤鸣余音", "命定值保持 1/2")
	state = env.store.state(t, env.stateKey(0, 3001))
	if state.Weapon.EpitomizedTarget != 2 || state.Weapon.FatePoints != 1 {
		t.Fatalf("same-target 定轨 changed state = %+v", state.Weapon)
	}

	env.sender.reset()
	if _, err := env.call("gachasim.epitomized", env.contextFor("#定轨 取消", cfg, 0, 3001)); err != nil {
		t.Fatal(err)
	}
	mustContain(t, env.sender.lastText(), "已取消武器定轨", "命定值已清空")
	state = env.store.state(t, env.stateKey(0, 3001))
	if state.Weapon.EpitomizedTarget != 0 || state.Weapon.FatePoints != 0 {
		t.Fatalf("state after cancel = %+v", state.Weapon)
	}

	// A target beyond a one-item UP list is rejected.
	oneWeaponCfg := env.config(map[string]any{"up5_weapon": []string{"唯一五星"}})
	env.sender.reset()
	if _, err := env.call("gachasim.epitomized", env.contextFor("#定轨 2", oneWeaponCfg, 0, 3001)); err != nil {
		t.Fatal(err)
	}
	mustContain(t, env.sender.lastText(), "当前只配置了 1 把可用于定轨的 UP 五星武器")
}

func TestHandlerGatesAndGracefulFailures(t *testing.T) {
	env := newTestEnv(t)
	cfg := env.config(nil)

	result, err := env.call("gachasim.single", env.contextFor("#单抽", env.config(map[string]any{"enabled": false}), 0, 3001))
	if err != nil || result != sdk.Next || len(env.sender.snapshot()) != 0 || env.store.gets != 0 {
		t.Fatalf("disabled = %v, %v messages=%d gets=%d", result, err, len(env.sender.snapshot()), env.store.gets)
	}

	selfCtx := env.contextFor("#单抽", cfg, 0, 9001)
	selfCtx.Event.UserID = 9001
	result, err = env.call("gachasim.single", selfCtx)
	if err != nil || result != sdk.Next || len(env.sender.snapshot()) != 0 {
		t.Fatalf("self message = %v, %v", result, err)
	}

	claimedCtx := env.contextFor("#单抽", cfg, 0, 3001)
	claimedCtx.Commands = highArbiter{}
	result, err = env.call("gachasim.single", claimedCtx)
	if err != nil || result != sdk.Next || len(env.sender.snapshot()) != 0 {
		t.Fatalf("higher-priority claim = %v, %v", result, err)
	}

	result, err = env.call("gachasim.single", &sdk.Context{Config: cfg})
	if err != nil || result != sdk.Next {
		t.Fatalf("nil context = %v, %v", result, err)
	}

	noStoreCtx := env.contextFor("#单抽", cfg, 0, 3001)
	noStoreCtx.Store = nil
	result, err = env.call("gachasim.single", noStoreCtx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("nil store = %v, %v", result, err)
	}
	mustContain(t, env.sender.lastText(), "抽卡存储暂不可用")

	// Corrupt state is refused and not overwritten.
	env.sender.reset()
	key := env.stateKey(0, 3002)
	corrupt := []byte("{not-json")
	if err := env.store.Set(context.Background(), key, corrupt, 0); err != nil {
		t.Fatal(err)
	}
	result, err = env.call("gachasim.single", env.contextFor("#单抽", cfg, 0, 3002))
	if err != nil || result != sdk.Stop {
		t.Fatalf("corrupt state = %v, %v", result, err)
	}
	mustContain(t, env.sender.lastText(), "抽卡记录已损坏")
	raw, ok := env.store.raw(key)
	if !ok || string(raw) != string(corrupt) {
		t.Fatalf("corrupt state was overwritten: %q", raw)
	}

	// Foreign version records are also refused.
	env.sender.reset()
	foreign := []byte(`{"version":99}`)
	if err := env.store.Set(context.Background(), env.stateKey(0, 3003), foreign, 0); err != nil {
		t.Fatal(err)
	}
	result, err = env.call("gachasim.single", env.contextFor("#单抽", cfg, 0, 3003))
	if err != nil || result != sdk.Stop {
		t.Fatalf("foreign version = %v, %v", result, err)
	}
	mustContain(t, env.sender.lastText(), "抽卡记录已损坏")

	// Reply failures propagate.
	env.store.failCAS = 0
	env.sender.fail = errors.New("send failed")
	result, err = env.call("gachasim.epitomized", env.contextFor("#定轨", cfg, 0, 3001))
	if err == nil || result != sdk.Stop {
		t.Fatalf("send failure = %v, %v", result, err)
	}
}

func TestCASConflictRetriesAndConcurrentDraws(t *testing.T) {
	env := newTestEnv(t)
	cfg := env.config(nil)

	// Two forced CAS conflicts must be retried transparently.
	env.store.failCAS = 2
	env.rng.reset(9999)
	result, err := env.call("gachasim.single", env.contextFor("#单抽", cfg, 0, 4001))
	if err != nil || result != sdk.Stop {
		t.Fatalf("retry single = %v, %v", result, err)
	}
	state := env.store.state(t, env.stateKey(0, 4001))
	if state.Today.Pulls != 1 || state.Pink != 99 {
		t.Fatalf("state after retry = %+v", state)
	}
	if env.store.failCAS != 0 {
		t.Fatalf("failCAS remaining = %d", env.store.failCAS)
	}

	// Concurrent single draws must serialize without lost updates. The
	// concurrency environment uses the thread-safe global RNG.
	env2 := newTestEnv(t)
	built := NewWithOptions(Options{
		Now:      func() time.Time { return env2.now },
		Location: env2.loc,
	}).(plugin)
	env2.plugin = built
	env2.router = newMultiRuleRouter()
	if err := built.Register(env2.router); err != nil {
		t.Fatalf("Register concurrency env: %v", err)
	}
	concurrentCfg := env2.config(map[string]any{"daily_pink": 100})
	const workers = 20
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	start := make(chan struct{})
	for index := 0; index < workers; index++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			ctx := env2.contextFor("#单抽", concurrentCfg, 0, 5001)
			if _, callErr := env2.call("gachasim.single", ctx); callErr != nil {
				errs <- callErr
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for callErr := range errs {
		t.Fatalf("concurrent handler error: %v", callErr)
	}
	if messages := len(env2.sender.snapshot()); messages != workers {
		t.Fatalf("concurrent replies = %d, want %d", messages, workers)
	}
	final := env2.store.state(t, env2.stateKey(0, 5001))
	if final.Today.Pulls != workers || final.Week.Pulls != workers || final.Pink != 100-workers {
		t.Fatalf("concurrent final state = %+v", final)
	}
	if final.Today.FiveCount < 0 || final.Today.FiveCount > final.Today.Pulls {
		// Five stars cannot be negative or exceed the number of pulls.
		t.Fatalf("pity invariant broken: pulls=%d five=%d pity5=%d", final.Today.Pulls, final.Today.FiveCount, final.Role.Pity5)
	}
	if final.Today.FiveCount == 0 {
		// Without a 5-star every pull increments pity5; this catches lost updates.
		if final.Role.Pity5 != final.Today.Pulls {
			t.Fatalf("pity invariant broken: pulls=%d five=%d pity5=%d", final.Today.Pulls, final.Today.FiveCount, final.Role.Pity5)
		}
	} else if final.Role.Pity5 < 0 || final.Role.Pity5 > final.Today.Pulls-final.Today.FiveCount {
		// A 5-star resets pity5, so remaining pulls bound the current pity.
		t.Fatalf("pity invariant broken: pulls=%d five=%d pity5=%d", final.Today.Pulls, final.Today.FiveCount, final.Role.Pity5)
	}
	if env2.store.cas < workers {
		t.Fatalf("CAS calls = %d, want at least %d", env2.store.cas, workers)
	}
}

func TestStateScopedPerAccountGroupAndUser(t *testing.T) {
	env := newTestEnv(t)
	cfg := env.config(nil)
	env.rng.reset(9999)
	// Same account and user in group 7001, group 7002 and private stay isolated.
	for _, scope := range []struct {
		group int64
		text  string
	}{
		{7001, "#单抽"},
		{7002, "#单抽"},
		{0, "#单抽"},
	} {
		if _, err := env.call("gachasim.single", env.contextFor(scope.text, cfg, scope.group, 3001)); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{
		"state:v1:9001:group:7001:3001",
		"state:v1:9001:group:7002:3001",
		"state:v1:9001:private:3001",
	} {
		state := env.store.state(t, key)
		if state.Today.Pulls != 1 || state.Pink != 99 {
			t.Fatalf("%s state = %+v", key, state)
		}
	}
	// A different bot account gets a fresh namespace.
	accountCtx := env.contextFor("#单抽", cfg, 0, 3001)
	accountCtx.Runtime.AccountID = 9002
	accountCtx.Event.SelfID = 9002
	if _, err := env.call("gachasim.single", accountCtx); err != nil {
		t.Fatal(err)
	}
	if _, ok := env.store.raw("state:v1:9002:private:3001"); !ok {
		t.Fatal("second account state key missing")
	}
}

func TestCoinCommandTextAndHistoryCapped(t *testing.T) {
	state := newUserState()
	state.Version = stateVersion
	state.Today = periodStats{Pulls: 1, FiveCount: 3, FiveStars: []fiveStarRecord{{Name: "A", Pity: 1}, {Name: "B", Pity: 2}, {Name: "C", Pity: 3}}}
	state.Week = state.Today
	sanitizePeriod(&state.Today)
	line := todayLine(state)
	mustContain(t, line, "今日 1 抽 · 五星 3 个", "A（1抽）", "B（2抽）", "C（3抽）")

	var records []fiveStarRecord
	for index := 0; index < maxStoredFiveStars+5; index++ {
		records = append(records, fiveStarRecord{Name: "N" + counterString(index), Pity: index})
	}
	period := periodStats{FiveCount: len(records), FiveStars: records}
	sanitizePeriod(&period)
	if len(period.FiveStars) != maxStoredFiveStars || period.FiveStars[0].Name != "N5" {
		t.Fatalf("capped records len=%d first=%+v", len(period.FiveStars), period.FiveStars[0])
	}
}

func TestMalformedStateFieldsAreRepaired(t *testing.T) {
	state := newUserState()
	state.DayKey = "stale-day"
	state.WeekKey = "stale-week"
	state.CoinDay = "stale-day"
	state.Pink = -3
	state.Role = poolState{Pity5: -2, Pity4: -1, Guarantee5: true}
	state.Weapon = poolState{EpitomizedTarget: 9, FatePoints: 7}
	state.Standard = poolState{Guarantee5: true, Guarantee4: true, EpitomizedTarget: 1, FatePoints: 1}
	state.Today = periodStats{Pulls: -1, FiveCount: -2}
	cfg := defaultConfig()
	loc := time.FixedZone("CST", 8*3600)
	granted := normalizeState(&state, time.Date(2026, 12, 17, 10, 0, 0, 0, loc), loc, cfg)
	if !granted || state.Pink != cfg.DailyPink || state.Blue != cfg.DailyBlue {
		t.Fatalf("normalize did not grant quota: granted=%v pink=%d blue=%d", granted, state.Pink, state.Blue)
	}
	if state.Role.Pity5 != 0 || state.Role.Pity4 != 0 || !state.Role.Guarantee5 {
		t.Fatalf("role sanitize = %+v", state.Role)
	}
	if state.Weapon.EpitomizedTarget != 0 || state.Weapon.FatePoints != 0 {
		t.Fatalf("weapon sanitize = %+v", state.Weapon)
	}
	if state.Standard.Guarantee5 || state.Standard.Guarantee4 || state.Standard.EpitomizedTarget != 0 || state.Standard.FatePoints != 0 {
		t.Fatalf("standard sanitize = %+v", state.Standard)
	}
	if state.Today.Pulls != 0 || state.Today.FiveCount != 0 {
		t.Fatalf("today sanitize = %+v", state.Today)
	}
}

func TestCorruptJSONVersionCheck(t *testing.T) {
	key := "state:v1:1:private:2"
	store := newMemStore()
	if _, err := updateUserState(context.Background(), store, key, func(state *userState) (string, bool, error) {
		return "ok", true, nil
	}); err != nil {
		t.Fatalf("fresh state update: %v", err)
	}
	raw, ok := store.raw(key)
	if !ok {
		t.Fatal("state missing after update")
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil || decoded["version"] != float64(stateVersion) {
		t.Fatalf("stored state = %s", raw)
	}
}
