package profile

import (
	"fmt"
	"strings"
	"testing"
)

func nativeDamageMatrixFixture() map[string]any {
	data := nativeCardViewFixture()
	attrs := make([]any, 0, 5)
	for _, title := range []string{"大攻击", "小攻击", "大生命", "暴击率", "暴击伤害"} {
		attrs = append(attrs, map[string]any{
			"title": title, "format": "pct", "value": 3.885, "type": "normal", "text": "3.89%",
		})
	}
	matrix := make([][]any, 0, 5)
	for row := 0; row < 5; row++ {
		cells := make([]any, 0, 5)
		for column := 0; column < 5; column++ {
			if row == column {
				cells = append(cells, map[string]any{"type": "na"})
				continue
			}
			cellType := "avg"
			value := "+0"
			if column > row {
				cellType = "gt"
				value = fmt.Sprintf("+%d", (column-row)*11)
			} else if column < row {
				cellType = "lt"
				value = fmt.Sprintf("-%d", (row-column)*7)
			}
			cells = append(cells, map[string]any{
				"type": cellType, "dmg": "32,000", "avg": "26,000", "val": value,
			})
		}
		matrix = append(matrix, cells)
	}
	ret := []any{
		map[string]any{"title": "半血开E重击", "dmg": "NaN", "avg": "26,430"},
		map[string]any{"title": "半血开E重击蒸发", "dmg": "51,269", "avg": "41,816"},
		map[string]any{"title": "单人循环流畅度", "dmg": "112.4%", "type": "text"},
	}
	data["dmgCalc"] = map[string]any{
		"enemyLv": 103,
		"ret":     ret,
		"msg":     []any{"默认推荐：半血开E重击蒸发"},
		"dmgCfg": map[string]any{
			"title": "半血开E重击蒸发", "userIdx": 1,
			"basicRet": map[string]any{"title": "半血开E重击蒸发", "dmg": "51,269", "avg": "41,816"},
			"attr":     attrs,
		},
		"dmgRet": matrix,
	}
	return data
}

func TestParseNativeProfileViewDecodesDamageMatrixAndDefaultHighlight(t *testing.T) {
	view, err := parseNativeProfileView(cachedNativeCardMap(t, nativeDamageMatrixFixture()), 0)
	if err != nil {
		t.Fatal(err)
	}
	if view.EnemyLv != 103 || view.DamageCfg == nil || view.DamageCfg.UserIdx != 1 {
		t.Fatalf("damage cfg = %+v enemyLv=%d", view.DamageCfg, view.EnemyLv)
	}
	if len(view.DamageCfg.Attrs) != 5 || view.DamageCfg.Attrs[0].Title != "大攻击" || view.DamageCfg.Attrs[0].Step != "3.89%" {
		t.Fatalf("damage attrs = %+v", view.DamageCfg.Attrs)
	}
	if view.DamageCfg.BasicTitle != "半血开E重击蒸发" || view.DamageCfg.BasicDamage != "51,269" || view.DamageCfg.BasicAverage != "41,816" {
		t.Fatalf("damage basic = %+v", view.DamageCfg)
	}
	if len(view.DamageMatrix) != 5 || len(view.DamageMatrix[0].Cells) != 5 {
		t.Fatalf("damage matrix = %+v", view.DamageMatrix)
	}
	if view.DamageMatrix[0].Cells[0].Type != "na" || view.DamageMatrix[0].Cells[0].Value != "-" {
		t.Fatalf("diagonal cell = %+v", view.DamageMatrix[0].Cells[0])
	}
	if view.DamageMatrix[0].Cells[1].Tone != "up" || view.DamageMatrix[1].Cells[0].Tone != "down" {
		t.Fatalf("matrix tones = %+v / %+v", view.DamageMatrix[0].Cells[1], view.DamageMatrix[1].Cells[0])
	}
	if len(view.Damage) != 3 || view.Damage[0].Active || !view.Damage[1].Active || view.Damage[2].Type != "text" {
		t.Fatalf("damage rows = %+v", view.Damage)
	}
	if view.Damage[0].Damage != "-" {
		t.Fatalf("NaN damage was not normalized: %+v", view.Damage[0])
	}

	explicit, err := parseNativeProfileView(cachedNativeCardMap(t, nativeDamageMatrixFixture()), 1)
	if err != nil {
		t.Fatal(err)
	}
	if !explicit.Damage[0].Active || explicit.Damage[1].Active {
		t.Fatalf("explicit damage index was not respected: %+v", explicit.Damage)
	}
}

func TestNativeDamageZeroUserIdxHighlightsFirstRow(t *testing.T) {
	fixture := nativeDamageMatrixFixture()
	damage := fixture["dmgCalc"].(map[string]any)
	cfg := damage["dmgCfg"].(map[string]any)
	cfg["userIdx"] = 0
	cfg["title"] = "半血开E重击"
	cfg["basicRet"] = map[string]any{"title": "半血开E重击", "dmg": "NaN", "avg": "26,430"}

	view, err := parseNativeProfileView(cachedNativeCardMap(t, fixture), 0)
	if err != nil {
		t.Fatal(err)
	}
	if view.DamageCfg == nil || view.DamageCfg.UserIdx != 0 {
		t.Fatalf("damage cfg = %+v, want userIdx 0", view.DamageCfg)
	}
	if len(view.Damage) < 2 || !view.Damage[0].Active || view.Damage[1].Active {
		t.Fatalf("zero userIdx did not highlight #1: %+v", view.Damage)
	}

	p := nativeCardTestPlugin(t)
	view.Mode = "dmg"
	writeNativeCardTestAsset(t, p.resourceRoot, view.Splash)
	writeNativeCardTestAsset(t, p.resourceRoot, view.Weapon.Img)
	document, _, err := p.renderNativeProfileDocument(view)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(document, `class="damage-row active"`); got != 1 {
		t.Fatalf("active damage rows = %d, want 1", got)
	}
	if !strings.Contains(document, `class="damage-row active"><span class="damage-index">#1</span>`) {
		t.Fatalf("first damage row was not rendered active")
	}
}

func TestNativeDamageMatrixTemplateAndHeight(t *testing.T) {
	p := nativeCardTestPlugin(t)
	view, err := parseNativeProfileView(cachedNativeCardMap(t, nativeDamageMatrixFixture()), 0)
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
		"圣遗物词条收益", "半血开E重击蒸发", "大攻击", "3.89%",
		`class="matrix-cell up"`, `class="matrix-cell down"`, `class="matrix-cell na"`,
		"damage-row-text", "112.4%", "DAMAGE CALC",
	} {
		if !strings.Contains(document, want) {
			t.Errorf("damage HTML misses %q", want)
		}
	}
	if got := strings.Count(document, `class="matrix-cell `); got != 25 {
		t.Fatalf("matrix cells = %d, want 25", got)
	}
	withoutMatrix := view
	withoutMatrix.DamageMatrix = nil
	if delta := height - nativeProfileCardHeight(withoutMatrix); delta != nativeSectionHeight+nativeDamageMatrixHeight(5) {
		t.Fatalf("matrix height delta = %d, want %d", delta, nativeSectionHeight+nativeDamageMatrixHeight(5))
	}
}

func TestNativeDamageHeightCalibration(t *testing.T) {
	dmg := nativeProfileView{
		Mode: "dmg",
		Damage: []nativeDamageView{
			{Index: 1, Title: "重击", Type: "crit"},
			{Index: 2, Title: "循环流畅度", Type: "text"},
			{Index: 3, Title: "蒸发", Type: "avg"},
		},
	}
	if got, want := nativeDamageListHeight(dmg, len(dmg.Damage)), 33+3+28+3+33; got != want {
		t.Fatalf("dmg list height = %d, want %d", got, want)
	}
	if got, want := nativeDamageMatrixHeight(5), 20+34+8+38+5*34+3; got != want {
		t.Fatalf("5x5 matrix height = %d, want %d", got, want)
	}
	profile := dmg
	profile.Mode = "profile"
	if got, want := nativeDamageListHeight(profile, len(profile.Damage)), 46+6+46+6+46; got != want {
		t.Fatalf("profile list height = %d, want %d", got, want)
	}
}

func TestNativeTextDamageFallsBackToAverage(t *testing.T) {
	p := nativeCardTestPlugin(t)
	view := nativeProfileView{
		UID: "100000001", Game: "gs", Mode: "dmg", Name: "文本行角色",
		Damage: []nativeDamageView{{Index: 1, Title: "循环流畅度", Type: "text", Average: "88.8%"}},
	}
	document, _, err := p.renderNativeProfileDocument(view)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(document, "88.8%") || strings.Contains(document, "暴击") {
		t.Fatalf("text-only row rendered incorrectly")
	}
	if text := nativeProfileText(view); !strings.Contains(text, "循环流畅度：88.8%") {
		t.Fatalf("text fallback = %q", text)
	}
}
