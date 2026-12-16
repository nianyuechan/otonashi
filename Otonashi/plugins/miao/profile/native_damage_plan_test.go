package profile

import (
	"fmt"
	"strings"
	"testing"
)

// nativeDamagePlanFixture builds the shared damage fixture with a configurable
// plan count so the switcher derivation, chip cap and text-row marking can be
// asserted without touching the dmg package contract.
func nativeDamagePlanFixture(rows int, game string) map[string]any {
	data := nativeDamageMatrixFixture()
	if game != "" {
		data["game"] = game
	}
	damage := data["dmgCalc"].(map[string]any)
	ret := make([]any, 0, rows)
	for index := 0; index < rows; index++ {
		row := map[string]any{"title": fmt.Sprintf("方案%d", index+1), "dmg": "1,000", "avg": "800"}
		if index%3 == 2 {
			row["type"] = "text"
			row["dmg"] = "100%"
		}
		ret = append(ret, row)
	}
	damage["ret"] = ret
	cfg := damage["dmgCfg"].(map[string]any)
	cfg["userIdx"] = 1
	cfg["title"] = "方案2"
	cfg["basicRet"] = map[string]any{"title": "方案2", "dmg": "1,000", "avg": "800"}
	return data
}

func TestNativeDamagePlanSwitcherDerivesPlansAndPrefix(t *testing.T) {
	view, err := parseNativeProfileView(cachedNativeCardMap(t, nativeDamagePlanFixture(3, "sr")), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.DamagePlans) != 3 || view.DamagePlanOverflow != 0 {
		t.Fatalf("plans = %+v overflow=%d, want 3 plans and no overflow", view.DamagePlans, view.DamagePlanOverflow)
	}
	if view.DamagePlans[0].Active || !view.DamagePlans[1].Active || !view.DamagePlans[2].Text {
		t.Fatalf("plan flags = %+v, want userIdx plan active and text plan marked", view.DamagePlans)
	}
	if view.DamagePlanCommand != "*"+view.Name+"伤害N" {
		t.Fatalf("star rail command = %q, want the star prefix", view.DamagePlanCommand)
	}
	if view.DamagePlanActive != "#2 方案2" {
		t.Fatalf("active plan label = %q", view.DamagePlanActive)
	}

	explicit, err := parseNativeProfileView(cachedNativeCardMap(t, nativeDamagePlanFixture(3, "sr")), 3)
	if err != nil {
		t.Fatal(err)
	}
	if !explicit.DamagePlans[2].Active || explicit.DamagePlans[1].Active {
		t.Fatalf("explicit index did not move the active chip: %+v", explicit.DamagePlans)
	}
	if explicit.DamagePlanActive != "#3 方案3" {
		t.Fatalf("explicit active label = %q", explicit.DamagePlanActive)
	}

	genshin, err := parseNativeProfileView(cachedNativeCardMap(t, nativeDamagePlanFixture(2, "gs")), 0)
	if err != nil {
		t.Fatal(err)
	}
	if genshin.DamagePlanCommand != "#"+genshin.Name+"伤害N" {
		t.Fatalf("genshin command = %q, want the hash prefix", genshin.DamagePlanCommand)
	}
}

func TestNativeDamagePlanSwitcherCapsChips(t *testing.T) {
	view, err := parseNativeProfileView(cachedNativeCardMap(t, nativeDamagePlanFixture(12, "sr")), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.DamagePlans) != nativeDamagePlanChipLimit || view.DamagePlanOverflow != 12-nativeDamagePlanChipLimit {
		t.Fatalf("chips = %d overflow = %d, want %d and %d",
			len(view.DamagePlans), view.DamagePlanOverflow, nativeDamagePlanChipLimit, 12-nativeDamagePlanChipLimit)
	}
	if view.DamagePlans[nativeDamagePlanChipLimit-1].Index != nativeDamagePlanChipLimit {
		t.Fatalf("last chip = %+v", view.DamagePlans[nativeDamagePlanChipLimit-1])
	}
}

func TestNativeDamagePlanSwitcherSkipsSinglePlan(t *testing.T) {
	view, err := parseNativeProfileView(cachedNativeCardMap(t, nativeDamagePlanFixture(1, "sr")), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.DamagePlans) != 0 || view.DamagePlanOverflow != 0 || view.DamagePlanCommand != "" || view.DamagePlanActive != "" {
		t.Fatalf("single plan still produced a switcher: %+v / %q / %q",
			view.DamagePlans, view.DamagePlanCommand, view.DamagePlanActive)
	}
}

func TestNativeDamagePlanSwitcherTemplateHeightAndFallback(t *testing.T) {
	p := nativeCardTestPlugin(t)
	view, err := parseNativeProfileView(cachedNativeCardMap(t, nativeDamagePlanFixture(12, "gs")), 2)
	if err != nil {
		t.Fatal(err)
	}
	view.Mode = "dmg"
	writeNativeCardTestAsset(t, p.resourceRoot, view.Splash)
	writeNativeCardTestAsset(t, p.resourceRoot, view.Weapon.Img)
	document, height, err := p.renderNativeProfileDocument(view)
	if err != nil {
		t.Fatal(err)
	}
	assertNativeCardDocument(t, document, height)
	for _, want := range []string{
		`class="plan-switch"`, `class="plan-chip active"`, `class="plan-chip more">+4<`,
		`class="plan-switch-current">#2 方案2<`, "#" + view.Name + "伤害N",
	} {
		if !strings.Contains(document, want) {
			t.Errorf("plan switcher HTML misses %q", want)
		}
	}
	if got := strings.Count(document, `class="plan-chip`); got != nativeDamagePlanChipLimit+1 {
		t.Fatalf("chip count = %d, want %d chips plus the overflow chip", got, nativeDamagePlanChipLimit+1)
	}
	without := view
	without.DamagePlans, without.DamagePlanOverflow = nil, 0
	if delta := height - nativeProfileCardHeight(without); delta != nativeDamagePlanSwitchHeight {
		t.Fatalf("switcher height delta = %d, want %d", delta, nativeDamagePlanSwitchHeight)
	}
	text := nativeProfileText(view)
	if !strings.Contains(text, "【方案切换】当前 #2 方案2；发送 #"+view.Name+"伤害N 切换") {
		t.Fatalf("text fallback = %q", text)
	}
}

func TestNativeDamagePlanSwitcherEscapesTitles(t *testing.T) {
	p := nativeCardTestPlugin(t)
	view, err := parseNativeProfileView(cachedNativeCardMap(t, nativeDamagePlanFixture(2, "gs")), 0)
	if err != nil {
		t.Fatal(err)
	}
	view.Mode = "dmg"
	view.Damage[1].Title = `<script>alert(1)</script>`
	view.DamagePlans[1].Title = view.Damage[1].Title
	view.DamagePlanActive = "#2 " + view.Damage[1].Title
	writeNativeCardTestAsset(t, p.resourceRoot, view.Splash)
	writeNativeCardTestAsset(t, p.resourceRoot, view.Weapon.Img)
	document, _, err := p.renderNativeProfileDocument(view)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(document, "<script>") || !strings.Contains(document, "&lt;script&gt;") {
		t.Fatalf("plan title was not escaped")
	}
}
