package dmg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestLiveLiangshiCalculateHutaoAndFirefly(t *testing.T) {
	root := os.Getenv("MIAO_LIVE_RESOURCE_ROOT")
	if root == "" {
		t.Skip("MIAO_LIVE_RESOURCE_ROOT is required")
	}
	evidence := os.Getenv("MIAO_LIVE_EVIDENCE")
	if evidence == "" {
		t.Skip("MIAO_LIVE_EVIDENCE is required")
	}
	cases := []struct {
		slug      string
		minDetail int
		needText  bool
	}{
		{"gs-minigg--10000046--胡桃", 40, true},
		{"sr-mihomo--1310--流萤", 3, false},
	}
	for _, tc := range cases {
		t.Run(tc.slug, func(t *testing.T) {
			dir := filepath.Join(evidence, "dmg")
			inputData, err := os.ReadFile(filepath.Join(dir, tc.slug+".input.json"))
			if err != nil {
				t.Fatal(err)
			}
			var in liveCase
			if err := json.Unmarshal(inputData, &in); err != nil {
				t.Fatal(err)
			}
			in.ArtisOrder, err = decodeArtisOrder(inputData)
			if err != nil {
				t.Fatal(err)
			}
			base := Input{
				Game: in.Game, CharacterName: in.Character, EnemyLv: in.EnemyLv,
				Mode: "dmg", UID: in.UID, DS: in.DS, ResourceRoot: root, ArtisOrder: in.ArtisOrder,
			}
			native, err := Calculate(base)
			if err != nil {
				t.Fatalf("native: %v", err)
			}
			base.LiangshiCalc = true
			liangshi, err := Calculate(base)
			if err != nil {
				t.Fatalf("liangshi: %v", err)
			}
			ret := array(liangshi["ret"])
			if len(ret) < tc.minDetail {
				t.Fatalf("liangshi ret = %d, want at least %d", len(ret), tc.minDetail)
			}
			cfg := object(liangshi["dmgCfg"])
			if cfg == nil || numOrZero(get(cfg, "userIdx")) < 0 {
				t.Fatalf("liangshi dmgCfg = %#v", cfg)
			}
			attrCount := len(array(get(cfg, "attr")))
			matrix := array(liangshi["dmgRet"])
			if attrCount < 3 || len(matrix) != attrCount {
				t.Fatalf("liangshi matrix rows = %d, attrs = %d", len(matrix), attrCount)
			}
			for _, row := range matrix {
				if len(array(row)) != attrCount {
					t.Fatalf("liangshi matrix row = %#v", row)
				}
			}
			textRows := 0
			for _, row := range ret {
				if stringValue(get(row, "type")) == "text" {
					textRows++
				}
			}
			if tc.needText && textRows == 0 {
				t.Fatal("liangshi damage did not preserve any text row")
			}
			if native == nil {
				t.Fatal("native calculation returned nil")
			}

			profileBase := base
			profileBase.Mode = "profile"
			profileBase.LiangshiCalc = false
			profileNative, err := Calculate(profileBase)
			if err != nil {
				t.Fatal(err)
			}
			profileBase.LiangshiCalc = true
			profileLiangshi, err := Calculate(profileBase)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(profileNative, profileLiangshi) {
				t.Fatal("profile mode changed when liangshi-calc was enabled")
			}
		})
	}
}

func TestLiveLiangshiCalcBasicRealEvidence(t *testing.T) {
	root := os.Getenv("MIAO_LIVE_RESOURCE_ROOT")
	evidence := os.Getenv("MIAO_LIVE_EVIDENCE")
	if root == "" || evidence == "" {
		t.Skip("MIAO_LIVE_RESOURCE_ROOT and MIAO_LIVE_EVIDENCE are required")
	}
	slugs := []string{
		"gs-minigg--10000037--甘雨",
		"gs-minigg--10000052--雷电将军",
		"gs-minigg--10000060--夜兰",
		"gs-minigg--10000073--纳西妲",
	}
	for _, slug := range slugs {
		t.Run(slug, func(t *testing.T) {
			inputData, err := os.ReadFile(filepath.Join(evidence, "dmg", slug+".input.json"))
			if err != nil {
				t.Fatal(err)
			}
			var in liveCase
			if err := json.Unmarshal(inputData, &in); err != nil {
				t.Fatal(err)
			}
			in.ArtisOrder, err = decodeArtisOrder(inputData)
			if err != nil {
				t.Fatal(err)
			}
			base := Input{
				Game: in.Game, CharacterName: in.Character, EnemyLv: in.EnemyLv,
				Mode: "dmg", UID: in.UID, DS: in.DS, ResourceRoot: root, ArtisOrder: in.ArtisOrder,
				LiangshiCalc: true,
			}
			res, err := Calculate(base)
			if err != nil {
				t.Fatalf("Calculate(%s) with liangshi-calc: %v", slug, err)
			}
			if len(array(res["ret"])) == 0 || object(res["dmgCfg"]) == nil || len(array(res["dmgRet"])) == 0 {
				t.Fatalf("Calculate(%s) returned incomplete dmg payload: %#v", slug, res)
			}
			base.Mode = "profile"
			base.LiangshiCalc = false
			pNative, err := Calculate(base)
			if err != nil {
				t.Fatal(err)
			}
			base.LiangshiCalc = true
			pLiangshi, err := Calculate(base)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(pNative, pLiangshi) {
				t.Fatal("profile mode changed when liangshi-calc was enabled")
			}
		})
	}
}

func TestLiveLiangshiAllGSCharactersLoadWithoutFallback(t *testing.T) {
	root := os.Getenv("MIAO_LIVE_RESOURCE_ROOT")
	if root == "" {
		t.Skip("MIAO_LIVE_RESOURCE_ROOT is required")
	}
	gsDir := filepath.Join(root, "plugins", "liangshi-calc", "damage", "liangshi-gs")
	entries, err := os.ReadDir(gsDir)
	if err != nil {
		t.Skipf("liangshi-gs not present: %v", err)
	}

	aliasDirs := map[string]bool{
		"草主": true, "风主": true, "火主": true,
		"雷主": true, "水主": true, "岩主": true, "原主": true,
	}
	var targets []string
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == "data" || entry.Name() == "weapon" || entry.Name() == "artifact" || aliasDirs[entry.Name()] {
			continue
		}
		if entry.Name() == "旅行者" {
			subEntries, err := os.ReadDir(filepath.Join(gsDir, "旅行者"))
			if err != nil {
				t.Fatal(err)
			}
			for _, sub := range subEntries {
				if sub.IsDir() {
					targets = append(targets, "旅行者/"+sub.Name())
				}
			}
			if firstLiangshiRulePath(filepath.Join(gsDir, "旅行者")) != "" {
				targets = append(targets, "旅行者/null")
			}
			continue
		}
		if firstLiangshiRulePath(filepath.Join(gsDir, entry.Name())) != "" {
			targets = append(targets, entry.Name())
		}
	}
	if len(targets) < 100 {
		t.Fatalf("unexpectedly small GS target count = %d", len(targets))
	}

	for _, name := range targets {
		t.Run(name, func(t *testing.T) {
			in := Input{
				Game:          "gs",
				CharacterName: name,
				Mode:          "dmg",
				UID:           "100000001",
				ResourceRoot:  root,
				LiangshiCalc:  true,
				DS:            map[string]any{"elem": "anemo"},
			}
			if name == "旅行者/null" {
				in.DS["id"] = float64(10000007)
				in.DS["elem"] = "null"
			} else if len(name) > len("旅行者/") && name[:len("旅行者/")] == "旅行者/" {
				in.DS["id"] = float64(10000007)
				in.DS["elem"] = name[len("旅行者/"):]
			}
			mod, charData, createdBy, ok := loadLiangshiCharacter(in, name)
			if name == "旅行者/null" {
				// meta-gs has per-element directories rather than 旅行者/null/data.json;
				// fallback resolution should still keep a real element Traveler working.
				return
			}
			if !ok || mod == nil || charData == nil {
				t.Fatalf("loadLiangshiCharacter(%q) fell back (createdBy=%q)", name, createdBy)
			}
			if len(array(mod.Exports["details"])) == 0 {
				t.Fatalf("loadLiangshiCharacter(%q) produced empty details", name)
			}
			in.DS = syntheticGSDS(name, charData)
			res, err := Calculate(in)
			if err != nil {
				t.Fatalf("Calculate(%q) error: %v", name, err)
			}
			if len(array(res["ret"])) == 0 {
				t.Fatalf("Calculate(%q) produced empty ret", name)
			}
			cfg := object(res["dmgCfg"])
			if cfg == nil || len(array(res["dmgRet"])) == 0 {
				t.Fatalf("Calculate(%q) missing dmgCfg/dmgRet: %#v", name, res)
			}
		})
	}
}

func TestLiveLiangshiAllSRCharactersLoadWithoutFallback(t *testing.T) {
	root := os.Getenv("MIAO_LIVE_RESOURCE_ROOT")
	if root == "" {
		t.Skip("MIAO_LIVE_RESOURCE_ROOT is required")
	}
	srDir := filepath.Join(root, "plugins", "liangshi-calc", "damage", "liangshi-sr")
	entries, err := os.ReadDir(srDir)
	if err != nil {
		t.Skipf("liangshi-sr not present: %v", err)
	}

	type target struct {
		ruleName string
		metaName string
		alias    string
	}
	var targets []target
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == "data" || name == "weapon" || name == "artifact" {
			continue
		}
		if firstLiangshiRulePath(filepath.Join(srDir, name)) == "" {
			continue
		}
		metaName := name
		alias := ""
		switch name {
		case "开拓者存护":
			metaName, alias = "星·存护", "穹·存护"
		case "开拓者毁灭":
			metaName, alias = "星·毁灭", "穹·毁灭"
		case "开拓者同谐":
			metaName, alias = "星·同谐", "穹·同谐"
		}
		if _, err := os.Stat(filepath.Join(root, "plugins", "miao-plugin", "resources", "meta-sr", "character", metaName, "data.json")); err != nil {
			t.Fatalf("meta-sr data for %q (%s): %v", name, metaName, err)
		}
		targets = append(targets, target{ruleName: name, metaName: metaName, alias: alias})
	}
	if len(targets) != 65 {
		t.Fatalf("unexpectedly small SR target count = %d, want 65", len(targets))
	}

	for _, tc := range targets {
		tc := tc
		t.Run(tc.ruleName, func(t *testing.T) {
			metaDir := filepath.Join(root, "plugins", "miao-plugin", "resources", "meta-sr", "character", tc.metaName)
			charData, err := readJSONObject(filepath.Join(metaDir, "data.json"))
			if err != nil {
				t.Fatal(err)
			}
			in := Input{
				Game:          "sr",
				CharacterName: tc.metaName,
				EnemyLv:       80,
				Mode:          "dmg",
				UID:           "100000001",
				ResourceRoot:  root,
				LiangshiCalc:  true,
				DS:            syntheticSRDS(charData),
			}
			mod, loadedData, createdBy, ok := loadLiangshiCharacter(in, tc.metaName)
			if !ok || mod == nil || loadedData == nil {
				t.Fatalf("loadLiangshiCharacter(%q) fell back (createdBy=%q)", tc.metaName, createdBy)
			}
			if createdBy == "" || createdBy == "喵喵" {
				t.Fatalf("loadLiangshiCharacter(%q) kept native creator %q", tc.metaName, createdBy)
			}
			if len(array(mod.Exports["details"])) == 0 {
				t.Fatalf("loadLiangshiCharacter(%q) produced empty details", tc.metaName)
			}
			in.DS = syntheticSRDS(loadedData)
			res, err := Calculate(in)
			if err != nil {
				t.Fatalf("Calculate(%q) error: %v", tc.metaName, err)
			}
			if res == nil || len(array(res["ret"])) == 0 {
				t.Fatalf("Calculate(%q) produced empty ret", tc.metaName)
			}
			cfg := object(res["dmgCfg"])
			if cfg == nil || len(array(res["dmgRet"])) == 0 {
				t.Fatalf("Calculate(%q) missing dmgCfg/dmgRet: %#v", tc.metaName, res)
			}
			if tc.alias == "" {
				return
			}

			aliasData, err := readJSONObject(filepath.Join(root, "plugins", "miao-plugin", "resources", "meta-sr", "character", tc.alias, "data.json"))
			if err != nil {
				t.Fatal(err)
			}
			aliasIn := in
			aliasIn.CharacterName = tc.alias
			aliasIn.DS = syntheticSRDS(aliasData)
			aliasMod, _, aliasCreated, ok := loadLiangshiCharacter(aliasIn, tc.alias)
			if !ok || aliasMod == nil {
				t.Fatalf("loadLiangshiCharacter(%q) fell back (createdBy=%q)", tc.alias, aliasCreated)
			}
			if len(array(aliasMod.Exports["details"])) == 0 {
				t.Fatalf("loadLiangshiCharacter(%q) produced empty details", tc.alias)
			}
			aliasRes, err := Calculate(aliasIn)
			if err != nil {
				t.Fatalf("Calculate(%q) error: %v", tc.alias, err)
			}
			if aliasRes == nil || len(array(aliasRes["ret"])) == 0 || object(aliasRes["dmgCfg"]) == nil {
				t.Fatalf("Calculate(%q) returned incomplete dmg payload", tc.alias)
			}
		})
	}
}

func TestLiveLiangshiSRCalcBasicRealEvidence(t *testing.T) {
	root := os.Getenv("MIAO_LIVE_RESOURCE_ROOT")
	evidence := os.Getenv("MIAO_LIVE_EVIDENCE")
	if root == "" || evidence == "" {
		t.Skip("MIAO_LIVE_RESOURCE_ROOT and MIAO_LIVE_EVIDENCE are required")
	}
	dir := filepath.Join(evidence, "dmg")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	tested := 0
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "sr-") || !strings.HasSuffix(name, ".input.json") {
			continue
		}
		slug := strings.TrimSuffix(name, ".input.json")
		inputData, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		var in liveCase
		if err := json.Unmarshal(inputData, &in); err != nil {
			t.Fatal(err)
		}
		in.ArtisOrder, err = decodeArtisOrder(inputData)
		if err != nil {
			t.Fatal(err)
		}
		ruleDir := filepath.Join(root, "plugins", "liangshi-calc", "damage", "liangshi-sr", liangshiRuleName("sr", in.Character))
		if firstLiangshiRulePath(ruleDir) == "" {
			t.Logf("skip %s: no liangshi-sr calc_basic.js for %q", slug, in.Character)
			continue
		}
		t.Run(slug, func(t *testing.T) {
			base := Input{
				Game: in.Game, CharacterName: in.Character, EnemyLv: in.EnemyLv,
				Mode: "dmg", UID: in.UID, DS: in.DS, ResourceRoot: root, ArtisOrder: in.ArtisOrder,
				LiangshiCalc: true,
			}
			res, err := Calculate(base)
			if err != nil {
				t.Fatalf("Calculate(%s) with liangshi-calc: %v", slug, err)
			}
			if res == nil || len(array(res["ret"])) == 0 || object(res["dmgCfg"]) == nil || len(array(res["dmgRet"])) == 0 {
				t.Fatalf("Calculate(%s) returned incomplete dmg payload: %#v", slug, res)
			}

			base.Mode = "profile"
			base.LiangshiCalc = false
			profileNative, err := Calculate(base)
			if err != nil {
				t.Fatal(err)
			}
			base.LiangshiCalc = true
			profileLiangshi, err := Calculate(base)
			if err != nil {
				t.Fatal(err)
			}
			if profileNative == nil || profileLiangshi == nil {
				t.Fatal("profile mode returned nil")
			}
			if !reflect.DeepEqual(profileNative, profileLiangshi) {
				t.Fatal("profile mode changed when liangshi-calc was enabled")
			}
		})
		tested++
	}
	if tested < 8 {
		t.Fatalf("unexpectedly small SR evidence coverage = %d, want at least 8", tested)
	}
}

func syntheticSRDS(charData map[string]any) map[string]any {
	stat := func(base, plus, pct float64) map[string]any {
		return map[string]any{"base": base, "plus": plus, "pct": pct}
	}
	treeIDs := keys(object(charData["tree"]))
	sort.Strings(treeIDs)
	trees := make([]any, len(treeIDs))
	for i, id := range treeIDs {
		trees[i] = id
	}
	talent := map[string]any{"a": 1.0, "e": 10.0, "q": 10.0, "t": 10.0}
	for _, key := range []string{"a2", "e1", "e2", "q2", "q3", "t2", "xe", "xe2", "me", "me2", "mt", "mt1", "mt2"} {
		talent[key] = 10.0
	}
	return map[string]any{
		"id":     numOrZero(charData["id"]),
		"level":  float64(80),
		"elem":   charData["elem"],
		"cons":   float64(0),
		"artis":  map[string]any{},
		"trees":  trees,
		"talent": talent,
		"weapon": map[string]any{
			"name":  "",
			"affix": float64(1),
			"level": float64(80),
		},
		"attr": map[string]any{
			"atk": float64(2000), "atkBase": float64(1000),
			"def": float64(1000), "defBase": float64(500),
			"hp": float64(10000), "hpBase": float64(5000),
			"speed": float64(134), "speedBase": float64(100),
			"recharge": float64(100), "cpct": float64(5), "cdmg": float64(50),
			"dmg": float64(0), "heal": float64(0), "enemydmg": float64(0),
			"effPct": float64(0), "effDef": float64(0), "stance": float64(100), "joy": float64(0),
			"_calc": true,
			"staticAttr": map[string]any{
				"atk":      stat(1000, 1000, 100),
				"def":      stat(500, 500, 100),
				"hp":       stat(5000, 5000, 100),
				"speed":    stat(100, 34, 0),
				"recharge": stat(0, 100, 0),
				"cpct":     stat(0, 5, 0),
				"cdmg":     stat(0, 50, 0),
				"dmg":      stat(0, 0, 0),
				"heal":     stat(0, 0, 0),
				"enemydmg": stat(0, 0, 0),
				"stance":   stat(0, 100, 0),
				"effPct":   stat(0, 0, 0),
				"effDef":   stat(0, 0, 0),
				"joy":      stat(0, 0, 0),
			},
		},
	}
}

func syntheticGSDS(name string, charData map[string]any) map[string]any {
	weaponByType := map[string]string{
		"sword":    "黎明神剑",
		"claymore": "以理服人",
		"polearm":  "黑缨枪",
		"bow":      "鸦羽弓",
		"catalyst": "讨龙英杰谭",
	}
	wName := weaponByType[stringValue(charData["weapon"])]
	if wName == "" {
		wName = "黎明神剑"
	}
	stat := func(base, plus, pct float64) map[string]any {
		return map[string]any{"base": base, "plus": plus, "pct": pct}
	}
	elem := stringValue(charData["elem"])
	if len(name) > len("旅行者/") && name[:len("旅行者/")] == "旅行者/" {
		elem = name[len("旅行者/"):]
	}
	if elem == "" || elem == "null" {
		elem = "anemo"
	}
	return map[string]any{
		"id":    numOrZero(charData["id"]),
		"level": float64(90),
		"elem":  elem,
		"cons":  float64(2),
		"artis": map[string]any{},
		"trees": []any{},
		"talent": map[string]any{
			"a": float64(10),
			"e": float64(10),
			"q": float64(10),
		},
		"weapon": map[string]any{
			"name":  wName,
			"affix": float64(5),
			"level": float64(90),
		},
		"attr": map[string]any{
			"atk": float64(2000), "atkBase": float64(800),
			"def": float64(900), "defBase": float64(700),
			"hp": float64(18000), "hpBase": float64(12000),
			"mastery": float64(120), "recharge": float64(140),
			"cpct": float64(60), "cdmg": float64(160),
			"dmg": float64(46.6), "phy": float64(0),
			"heal": float64(0), "shield": float64(0), "coloringDmg": float64(0),
			"_calc": true,
			"staticAttr": map[string]any{
				"atk":         stat(800, 311, 100),
				"def":         stat(700, 100, 10),
				"hp":          stat(12000, 4780, 10),
				"mastery":     stat(0, 120, 0),
				"recharge":    stat(0, 140, 0),
				"cpct":        stat(0, 60, 0),
				"cdmg":        stat(0, 160, 0),
				"dmg":         stat(0, 46.6, 0),
				"phy":         stat(0, 0, 0),
				"heal":        stat(0, 0, 0),
				"shield":      stat(0, 0, 0),
				"coloringDmg": stat(0, 0, 0),
			},
		},
	}
}
