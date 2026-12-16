package dmg

import (
	"math"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/plugins/miao/profile/jsmini"
)

func syntheticContext(game string) calcContext {
	rawAttr := map[string]any{
		"atk": 2000.0, "atkBase": 1000.0,
		"hp": 10000.0, "hpBase": 5000.0,
		"def": 1000.0, "defBase": 500.0,
		"mastery": 100.0, "recharge": 120.0,
		"cpct": 50.0, "cdmg": 100.0, "dmg": 20.0, "phy": 10.0,
		"staticAttr": map[string]any{
			"atk": map[string]any{"base": 1000.0, "plus": 500.0, "pct": 50.0},
			"hp":  map[string]any{"base": 5000.0, "plus": 2500.0, "pct": 50.0},
			"def": map[string]any{"base": 500.0, "plus": 250.0, "pct": 50.0},
			"dmg": map[string]any{"base": 0.0, "plus": 20.0, "pct": 0.0},
		},
	}
	elem := "cryo"
	charData := map[string]any{"weapon": "sword", "sp": 110.0}
	level, enemyLv := 90, 103
	if game == "sr" {
		elem = "量子"
		charData["weapon"] = "虚无"
		rawAttr["stance"] = 100.0
		rawAttr["enemydmg"] = 10.0
		rawAttr["joy"] = 0.0
		rawAttr["speed"] = 120.0
		rawAttr["speedBase"] = 100.0
		level, enemyLv = 80, 80
	}
	ds := map[string]any{
		"elem": elem, "attr": rawAttr,
		"weapon": map[string]any{"name": "test", "affix": 1.0, "level": float64(level)},
	}
	attr := originalAttr(ds, charData, game)
	return calcContext{Attr: attr, Level: level, EnemyLv: enemyLv, Game: game}
}

func requireClose(t *testing.T, got any, key string, want float64) {
	t.Helper()
	value := resultNum(got, key)
	tolerance := 1e-9 * math.Max(1, math.Abs(want))
	if math.IsNaN(value) || math.Abs(value-want) > tolerance {
		t.Fatalf("%s = %.17g, want %.17g", key, value, want)
	}
}

func gsDefense(ctx calcContext) float64 {
	level, enemy := float64(ctx.Level), float64(ctx.EnemyLv)
	return (level + 100) / (level + 100 + enemy + 100)
}

func TestCalcRetNormalAndCriticalClamp(t *testing.T) {
	ctx := syntheticContext("gs")
	got := calcRet(ctx, damageArgs{PctNum: 200})
	base := 2000 * 2 * 1.2 * gsDefense(ctx) * 0.9
	requireClose(t, got, "dmg", base*2)
	requireClose(t, got, "avg", base*1.5)

	set(get(ctx.Attr, "cpct"), "base", 150.0)
	got = calcRet(ctx, damageArgs{BasicNum: 100, Mode: "basic"})
	base = 100 * 1.2 * gsDefense(ctx) * 0.9
	requireClose(t, got, "dmg", base*2)
	requireClose(t, got, "avg", base*2)

	set(get(ctx.Attr, "cpct"), "base", -50.0)
	got = calcRet(ctx, damageArgs{BasicNum: 100, Mode: "basic"})
	requireClose(t, got, "dmg", base)
	requireClose(t, got, "avg", base)
}

func TestCalcRetGenshinResistanceSegments(t *testing.T) {
	ctx := syntheticContext("gs")
	set(get(ctx.Attr, "dmg"), "base", 0.0)
	set(get(ctx.Attr, "cpct"), "base", 0.0)
	for _, tc := range []struct {
		name string
		kx   float64
		want float64
	}{
		{name: "high", kx: -65, want: 1 / 3.25},
		{name: "middle", kx: 10, want: 1},
		{name: "negative", kx: 50, want: 1.2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			set(ctx.Attr, "kx", tc.kx)
			got := calcRet(ctx, damageArgs{BasicNum: 100, Mode: "basic"})
			requireClose(t, got, "avg", 100*gsDefense(ctx)*tc.want)
		})
	}
}

func TestCalcRetAmplifyingAndAdditiveReactions(t *testing.T) {
	t.Run("vaporize", func(t *testing.T) {
		ctx := syntheticContext("gs")
		set(get(ctx.Attr, "dmg"), "base", 0.0)
		set(get(ctx.Attr, "cpct"), "base", 0.0)
		set(ctx.Attr, "element", "水")
		set(ctx.Attr, "vaporize", 20.0)
		eleBase := 1.2 + (25.0/9.0)*100/1500
		got := calcRet(ctx, damageArgs{BasicNum: 100, Mode: "basic", Ele: "vaporize"})
		requireClose(t, got, "avg", 100*gsDefense(ctx)*0.9*eleBase*2)
	})
	t.Run("melt", func(t *testing.T) {
		ctx := syntheticContext("gs")
		set(get(ctx.Attr, "dmg"), "base", 0.0)
		set(get(ctx.Attr, "cpct"), "base", 0.0)
		set(ctx.Attr, "element", "火")
		set(ctx.Attr, "melt", 10.0)
		eleBase := 1.1 + (25.0/9.0)*100/1500
		got := calcRet(ctx, damageArgs{BasicNum: 100, Mode: "basic", Ele: "melt"})
		requireClose(t, got, "avg", 100*gsDefense(ctx)*0.9*eleBase*2)
	})
	t.Run("aggravate", func(t *testing.T) {
		ctx := syntheticContext("gs")
		set(get(ctx.Attr, "dmg"), "base", 0.0)
		set(get(ctx.Attr, "cpct"), "base", 0.0)
		set(ctx.Attr, "element", "雷")
		set(ctx.Attr, "aggravate", 20.0)
		eleBase := (1.2 + 5.0*100/1300) * eleBaseDmg[90]
		got := calcRet(ctx, damageArgs{BasicNum: 100, Mode: "basic", Ele: "aggravate"})
		requireClose(t, got, "avg", (100+eleBase*4.6)*gsDefense(ctx)*0.9)
	})
}

func TestCalcRetTransformativeReaction(t *testing.T) {
	ctx := syntheticContext("gs")
	set(ctx.Attr, "swirl", 20.0)
	set(ctx.Attr, "fykx", 40.0)
	set(ctx.Attr, "fypct", 10.0)
	set(ctx.Attr, "fybase", 5.0)
	set(ctx.Attr, "fyinc", 10.0)
	set(ctx.Attr, "fyplus", 7.0)
	base := eleBaseDmg[90]
	eleBase := 1.2 + 16.0*100/2100
	want := ((base*1.1+5)*eleBase*2.4 + base*0.1 + 7) * 1.15
	got := calcRet(ctx, damageArgs{Mode: "basic", Ele: "swirl", Talent: "fy"})
	requireClose(t, got, "avg", want)
}

func TestCalcRetStarRailBreakAndDamageReduction(t *testing.T) {
	ctx := syntheticContext("sr")
	set(get(ctx.Attr, "enemy"), "def", 20.0)
	set(get(ctx.Attr, "enemy"), "ignore", 10.0)
	set(ctx.Attr, "kx", 20.0)
	defNum := 1000.0 / (1000 + 1000*(1-0.3))
	got := calcRet(ctx, damageArgs{Mode: "basic", Ele: "fireBreak", Talent: "break"})
	requireClose(t, got, "avg", breakBaseDmg[80]*2*2*1.1*defNum*1.2*0.9)

	set(get(ctx.Attr, "superBreak"), "ignore", 15.0)
	defNum = 1000.0 / (1000 + 1000*(1-0.45))
	got = calcRet(ctx, damageArgs{Mode: "basic", Ele: "superBreak", Talent: "break"})
	requireClose(t, got, "avg", breakBaseDmg[80]*2*1.1*defNum*1.2*0.9)

	defNum = 1000.0 / (1000 + 1000*(1-0.3))
	got = calcRet(ctx, damageArgs{BasicNum: 100, Mode: "basic", Ele: "skillDot"})
	requireClose(t, got, "avg", 100*1.2*1.1*defNum*1.2*0.9)
}

func TestCalcAttrBuffKeyRouting(t *testing.T) {
	ctx := syntheticContext("gs")
	buff := jsmini.NewObject()
	buff.Set("title", "q=[qDmg] atk=[atkPlus] mastery=[mastery] def=[enemyDef] ignore=[ignore] multi=[multi]")
	data := jsmini.NewObject()
	data.Set("qDmg", 20.0)
	data.Set("atkPlus", 100.0)
	data.Set("mastery", 50.0)
	data.Set("enemyDef", 15.0)
	data.Set("ignore", 10.0)
	data.Set("multi", 25.0)
	buff.Set("data", data)
	meta := jsmini.NewObject()
	meta.Set("characterName", "test")
	meta.Set("cons", 0.0)
	meta.Set("trees", jsmini.NewObject())
	attr, msg, err := calcAttr(ctx.Attr, []any{buff}, nil, meta, nil, "", "", "", "gs")
	if err != nil {
		t.Fatal(err)
	}
	requireClose(t, get(attr, "q"), "dmg", 20)
	requireClose(t, get(attr, "atk"), "plus", 1100)
	requireClose(t, get(attr, "mastery"), "plus", 50)
	requireClose(t, get(attr, "enemy"), "def", 15)
	requireClose(t, get(attr, "enemy"), "ignore", 10)
	requireClose(t, attr, "multi", 25)
	wantMsg := "q=20.0 atk=100.0 mastery=50.0 def=15.0 ignore=10.0 multi=25.0"
	if len(msg) != 1 || msg[0] != wantMsg {
		t.Fatalf("msg = %#v, want %q", msg, wantMsg)
	}
}

func TestFormatCommaAndPct(t *testing.T) {
	for _, tc := range []struct {
		value any
		fix   int
		want  string
	}{
		{22918.6, 0, "22,919"},
		{1234567.25, 1, "1,234,567.3"},
		{15.0, 1, "15.0"},
		{3.885, 2, "3.88"},
		{-12345.6, 0, "-12,346"},
		{math.NaN(), 0, "NaN"},
	} {
		if got := comma(tc.value, tc.fix); got != tc.want {
			t.Errorf("comma(%v, %d) = %q, want %q", tc.value, tc.fix, got, tc.want)
		}
	}
	if got := pct(3.885, 2); got != "3.88%" {
		t.Errorf("pct(3.885, 2) = %q, want 3.88%%", got)
	}
}

func TestCalculateWithoutRule(t *testing.T) {
	got, err := Calculate(Input{Game: "gs", CharacterName: "不存在", DS: map[string]any{}, ResourceRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatalf("Calculate returned %#v, want nil", got)
	}
}
