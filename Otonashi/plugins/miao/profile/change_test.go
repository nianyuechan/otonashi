package profile

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestParseProfileChangeCommand(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name            string
		text            string
		wantName        string
		wantUID         string
		wantGame        string
		wantMode        string
		wantDmg         int
		wantTokens      []string
		wantLevel       int
		wantWeaponLevel int
		wantAffix       int
		wantCons        int
		wantTalent      map[string]int
		wantTrees       bool
		wantIndex       int
		wantUnsupported string
	}{
		{
			name: "weapon", text: "#胡桃换护摩", wantName: "胡桃", wantMode: "profile",
			wantTokens: []string{"护摩"},
		},
		{
			name: "weapon level affix", text: "#胡桃面板换护摩90级精1", wantName: "胡桃",
			wantMode: "profile", wantTokens: []string{"护摩"}, wantWeaponLevel: 90, wantAffix: 1,
		},
		{
			name: "artifact mode", text: "#胡桃圣遗物换魔女", wantName: "胡桃",
			wantMode: "artis", wantTokens: []string{"魔女"},
		},
		{
			name: "damage mode", text: "#胡桃伤害3换护摩", wantName: "胡桃",
			wantMode: "dmg", wantDmg: 3, wantTokens: []string{"护摩"},
		},
		{
			name: "uid prefix", text: "#123456789胡桃换护摩", wantName: "胡桃", wantUID: "123456789",
			wantMode: "profile", wantTokens: []string{"护摩"},
		},
		{
			name: "uid suffix", text: "#胡桃换护摩123456789", wantName: "胡桃", wantUID: "123456789",
			wantMode: "profile", wantTokens: []string{"护摩"},
		},
		{
			name: "ten digit uid", text: "#1234567890胡桃换护摩", wantName: "胡桃", wantUID: "1234567890",
			wantMode: "profile", wantTokens: []string{"护摩"},
		},
		{
			name: "two tokens", text: "#胡桃换护摩换魔女", wantName: "胡桃",
			wantMode: "profile", wantTokens: []string{"护摩", "魔女"},
		},
		{
			name: "level belongs to second token", text: "#胡桃换魔女换护摩90级", wantName: "胡桃",
			wantMode: "profile", wantTokens: []string{"魔女", "护摩"}, wantWeaponLevel: 90, wantIndex: 1,
		},
		{
			name: "cons", text: "#胡桃换2命", wantName: "胡桃", wantMode: "profile", wantCons: 2,
		},
		{
			name: "full cons", text: "#胡桃换满命", wantName: "胡桃", wantMode: "profile", wantCons: 6,
		},
		{
			name: "talent", text: "#胡桃换天赋10/9/9", wantName: "胡桃", wantMode: "profile",
			wantTalent: map[string]int{"a": 10, "e": 9, "q": 9},
		},
		{
			name: "character level", text: "#胡桃换90级", wantName: "胡桃", wantMode: "profile", wantLevel: 90,
		},
		{
			name: "star rail trees", text: "*遐蝶换满行迹", wantName: "遐蝶", wantGame: "sr",
			wantMode: "profile", wantTrees: true,
		},
		{
			name: "star rail light cone", text: "*遐蝶换测试光锥80级叠5", wantName: "遐蝶", wantGame: "sr",
			wantMode: "profile", wantTokens: []string{"测试光锥"}, wantWeaponLevel: 80, wantAffix: 5,
		},
		{
			name: "star rail relic mode", text: "#星铁遐蝶遗器换死水深潜的先驱", wantName: "遐蝶",
			wantGame: "sr", wantMode: "artis", wantTokens: []string{"死水深潜的先驱"},
		},
		{
			name: "combined", text: "#胡桃换护摩换魔女换2命换天赋10 9 9换90级", wantName: "胡桃",
			wantMode: "profile", wantTokens: []string{"护摩", "魔女"}, wantCons: 2,
			wantTalent: map[string]int{"a": 10, "e": 9, "q": 9}, wantLevel: 90,
		},
		{
			name: "cross uid unsupported", text: "#胡桃换123456789的武器",
			wantUnsupported: "跨角色",
		},
		{
			name: "single slot unsupported", text: "#胡桃换攻击沙",
			wantUnsupported: "单部位",
		},
		{
			name: "bare slot unsupported", text: "*遐蝶换球",
			wantUnsupported: "单部位",
		},
		{
			name: "multi set unsupported", text: "#胡桃换魔女+绝缘",
			wantUnsupported: "多套装",
		},
		{
			name: "bare weapon unsupported", text: "#胡桃换武器",
			wantUnsupported: "默认武器",
		},
		{
			name: "genshin trees unsupported", text: "#胡桃换满行迹",
			wantGame: "gs", wantUnsupported: "仅支持星铁",
		},
		{
			name: "two weapon levels unsupported", text: "#胡桃换护摩90级换魔女90级",
			wantUnsupported: "只能指定一把",
		},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			command, ok := parseProfileChangeCommand(test.text)
			if !ok {
				t.Fatalf("parseProfileChangeCommand(%q) did not match", test.text)
			}
			if test.wantUnsupported != "" {
				if !strings.Contains(command.Unsupported, test.wantUnsupported) {
					t.Fatalf("unsupported = %q, want substring %q", command.Unsupported, test.wantUnsupported)
				}
				return
			}
			if command.Unsupported != "" {
				t.Fatalf("unexpected unsupported: %q", command.Unsupported)
			}
			if command.Name != test.wantName || command.UID != test.wantUID ||
				command.Game != test.wantGame || command.Mode != test.wantMode ||
				command.DamageIndex != test.wantDmg {
				t.Fatalf("identity = %+v, want name=%q uid=%q game=%q mode=%q dmg=%d",
					command, test.wantName, test.wantUID, test.wantGame, test.wantMode, test.wantDmg)
			}
			change := command.Change
			if change == nil {
				t.Fatal("change is nil")
			}
			if strings.Join(change.Tokens, ",") != strings.Join(test.wantTokens, ",") {
				t.Errorf("tokens = %#v, want %#v", change.Tokens, test.wantTokens)
			}
			if test.wantLevel != 0 && (change.Level == nil || *change.Level != test.wantLevel) {
				t.Errorf("level = %v, want %d", change.Level, test.wantLevel)
			}
			if test.wantWeaponLevel != 0 && (change.WeaponLevel == nil || *change.WeaponLevel != test.wantWeaponLevel) {
				t.Errorf("weapon level = %v, want %d", change.WeaponLevel, test.wantWeaponLevel)
			}
			if test.wantAffix != 0 && (change.WeaponAffix == nil || *change.WeaponAffix != test.wantAffix) {
				t.Errorf("affix = %v, want %d", change.WeaponAffix, test.wantAffix)
			}
			if test.wantCons != 0 && (change.Cons == nil || *change.Cons != test.wantCons) {
				t.Errorf("cons = %v, want %d", change.Cons, test.wantCons)
			}
			if test.wantTalent != nil {
				if len(change.Talent) != len(test.wantTalent) {
					t.Errorf("talent = %#v, want %#v", change.Talent, test.wantTalent)
				}
				for key, value := range test.wantTalent {
					if change.Talent[key] != value {
						t.Errorf("talent[%q] = %d, want %d", key, change.Talent[key], value)
					}
				}
			}
			if change.TreesFull != test.wantTrees {
				t.Errorf("treesFull = %v, want %v", change.TreesFull, test.wantTrees)
			}
			if test.wantIndex != 0 && change.WeaponIndex != test.wantIndex {
				t.Errorf("weaponIndex = %d, want %d", change.WeaponIndex, test.wantIndex)
			}
		})
	}
}

func TestParseProfileChangeCommandRejectsPlainProfile(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"#胡桃面板", "#胡桃伤害3", "#胡桃圣遗物", "#胡桃换", "#换护摩", "#胡桃更新面板"} {
		if command, ok := parseProfileChangeCommand(text); ok {
			t.Errorf("parseProfileChangeCommand(%q) unexpectedly matched %+v", text, command)
		}
	}
}

func TestProfileChangeCacheKeyIsolation(t *testing.T) {
	t.Parallel()
	base := Request{Game: "gs", UID: "100000000", Name: "胡桃", Mode: "profile"}
	first := &ProfileChange{Tokens: []string{"护摩"}, WeaponIndex: 0}
	second := &ProfileChange{Tokens: []string{"魔女"}}
	base.Change = first
	firstKey := profileChangeCardKey(base, "gen-1")
	if firstKey != profileChangeCardKey(base, "gen-1") {
		t.Fatal("same change must produce a stable card key")
	}
	if firstKey == profileDetailCardKey(Request{Game: "gs", UID: "100000000", Name: "胡桃", Mode: "profile"}, "gen-1") {
		t.Fatal("change card key collides with normal detail key")
	}
	base.Change = second
	if firstKey == profileChangeCardKey(base, "gen-1") {
		t.Fatal("different changes must not share a card key")
	}
	base.Change = first
	if firstKey == profileChangeCardKey(base, "gen-2") {
		t.Fatal("different generations must not share a card key")
	}
}

func TestProfileChangeCacheKeyConcurrent(t *testing.T) {
	t.Parallel()
	const workers = 64
	var wait sync.WaitGroup
	keys := make([]string, workers)
	for index := 0; index < workers; index++ {
		index := index
		wait.Add(1)
		go func() {
			defer wait.Done()
			request := Request{
				Game: "gs", UID: "100000000", Name: "胡桃", Mode: "profile",
				Change: &ProfileChange{Tokens: []string{fmt.Sprintf("武器%d", index)}},
			}
			keys[index] = profileChangeCardKey(request, "gen")
		}()
	}
	wait.Wait()
	seen := map[string]bool{}
	for index, key := range keys {
		if key == "" {
			t.Fatalf("worker %d produced an empty key", index)
		}
		if seen[key] {
			t.Fatalf("worker %d collided on key %q", index, key)
		}
		seen[key] = true
	}
}

func TestProfileChangeSummaryAndCaption(t *testing.T) {
	t.Parallel()
	level, affix, cons := 90, 2, 3
	change := &ProfileChange{
		Tokens: []string{"护摩", "魔女"}, WeaponIndex: 0, WeaponLevel: &level, WeaponAffix: &affix,
		Cons: &cons, Talent: map[string]int{"a": 10, "e": 9, "q": 9}, Level: &level,
	}
	summary := change.Summary()
	for _, want := range []string{"护摩", "魔女", "Lv.90", "精2", "3命", "天赋10/9/9", "90级"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary %q misses %q", summary, want)
		}
	}
	caption := profileChangeCaption(change)
	if !strings.HasPrefix(caption, "【模拟换配装】") || !strings.Contains(caption, "非游戏实际数据") {
		t.Fatalf("caption = %q", caption)
	}
	if got := profileChangeCaption(nil); !strings.Contains(got, "模拟换配装") {
		t.Fatalf("nil caption = %q", got)
	}
}

func TestRenderNativeGenshinChangeRecalculatesWeaponLevelAndTalent(t *testing.T) {
	root := t.TempDir()
	writeNativeGSTestFile(t, root, "meta-gs/character/测试角色/data.json", `{
		"id": 90000001, "name": "测试角色", "abbr": "测试", "elem": "electro", "weapon": "polearm",
		"baseAttr": {"hp": 2000, "atk": 100, "def": 120},
		"talentId": {"1": "a", "2": "e", "3": "q"},
		"talentCons": {"a": 0, "e": 5, "q": 3},
		"attr": {"keys": ["hpBase", "atkBase", "defBase", "recharge"], "details": {
			"1": [1000, 50, 60, 0], "20": [2000, 100, 120, 0],
			"40": [3000, 150, 180, 0], "50": [3500, 175, 210, 0],
			"60": [4000, 200, 240, 0], "70": [4500, 225, 270, 0],
			"80": [5000, 250, 300, 0], "90": [5500, 275, 330, 0]
		}}
	}`)
	writeNativeGSTestFile(t, root, "meta-gs/weapon/polearm/data.json", `{
		"77": {"id": 77, "name": "测试武器", "star": 4},
		"78": {"id": 78, "name": "测试长枪", "star": 5}
	}`)
	writeNativeGSTestFile(t, root, "meta-gs/weapon/polearm/测试武器/data.json", `{
		"id": 77, "name": "测试武器", "star": 4,
		"attr": {"atk": {"1": 100, "20": 200}, "bonusKey": "recharge", "bonusData": {"1": 0, "20": 10}},
		"affixData": {"text": "测试$[0]效果", "datas": {"0": ["甲%", "乙%"]}}
	}`)
	writeNativeGSTestFile(t, root, "meta-gs/weapon/polearm/测试长枪/data.json", `{
		"id": 78, "name": "测试长枪", "star": 5,
		"attr": {"atk": {"1": 150, "20": 250, "40": 350, "50": 400, "60": 450, "70": 500, "80": 550, "90": 600},
		"bonusKey": "cpct", "bonusData": {"1": 0, "20": 5, "40": 10, "50": 15, "60": 20, "70": 25, "80": 30, "90": 35}},
		"affixData": {"text": "测试长枪$[0]效果", "datas": {"0": ["甲%", "乙%"]}}
	}`)
	writeNativeGSTestFile(t, root, "meta-gs/artifact/data.json", `{}`)
	for _, filename := range []string{"测试角色2.webp", "测试角色.webp", "测试角色10.webp"} {
		writeNativeGSTestFile(t, root, "profile/normal-character/测试角色/"+filename, filename)
	}

	raw := []byte(`{
		"uid": 41,
		"avatarInfoList": [
			{"avatarId": 90000002, "propMap": {"4001": {"val": "1"}}},
			{
				"avatarId": 90000001,
				"propMap": {"4001": {"val": "20"}, "1002": {"val": "0"}},
				"skillLevelMap": {"1": 1, "2": 2, "3": 3},
				"equipList": [{
					"itemId": 77,
					"weapon": {"level": 20, "promoteLevel": 0, "affixMap": {"77": 1}},
					"flat": {"itemType": "ITEM_WEAPON"}
				}],
				"fetterInfo": {"expLevel": 4}
			}
		]
	}`)
	now := time.Date(2026, time.December, 1, 8, 9, 0, 0, time.FixedZone("Asia/Shanghai", 8*60*60))
	baseline, err := renderNativeGenshin(raw, "mgg", Request{Name: "测试角色", UID: "42", Mode: "profile"}, root, now)
	if err != nil {
		t.Fatalf("baseline render: %v", err)
	}
	level, cons := 90, 1
	change := &ProfileChange{
		Tokens: []string{"测试长枪"}, WeaponIndex: 0, WeaponLevel: &level, Level: &level, Cons: &cons,
		Talent: map[string]int{"a": 10, "e": 10, "q": 10},
	}
	actual, err := renderNativeGenshin(raw, "mgg", Request{Name: "测试角色", UID: "42", Mode: "profile", Change: change}, root, now)
	if err != nil {
		t.Fatalf("changed render: %v", err)
	}
	data := nativeGSTestObject(t, actual, "data")
	if data["level"] != 90 || data["cons"] != 1 || data["dataSource"] != "面板变换" {
		t.Fatalf("changed data identity = %#v", data)
	}
	if summary, _ := actual["changeProfile"].(string); !strings.Contains(summary, "测试长枪") {
		t.Fatalf("changeProfile = %#v", actual["changeProfile"])
	}
	weapon := nativeGSTestObject(t, data, "weapon")
	if weapon["name"] != "测试长枪" || weapon["level"] != 90 {
		t.Fatalf("changed weapon = %#v", weapon)
	}
	baselineWeapon := nativeGSTestObject(t, nativeGSTestObject(t, baseline, "data"), "weapon")
	if weapon["attrs"].(map[string]any)["atkBase"] == baselineWeapon["attrs"].(map[string]any)["atkBase"] {
		t.Fatal("weapon attack did not change after the simulated weapon swap")
	}
	talent, ok := data["talent"].(map[string]nativeGSTalent)
	if !ok {
		t.Fatalf("talent = %#v, want map[string]nativeGSTalent", data["talent"])
	}
	for _, key := range []string{"a", "e", "q"} {
		if talent[key].Level != 10 {
			t.Errorf("talent[%q] = %#v, want level 10", key, talent[key])
		}
	}
}

func TestApplyNativeGSArtifactSetKeepsStats(t *testing.T) {
	t.Parallel()
	var set nativeGSArtifactSet
	if err := json.Unmarshal([]byte(`{"name":"新套","idxs":{
		"1":{"id":1,"name":"新花"},"2":{"id":2,"name":"新羽"},"3":{"id":3,"name":"新沙"},
		"4":{"id":4,"name":"新杯"},"5":{"id":5,"name":"新冠"}
	}}`), &set); err != nil {
		t.Fatal(err)
	}
	profile := &nativeGSProfile{Artifacts: map[int]*nativeGSArtifact{}}
	for position := 1; position <= 5; position++ {
		profile.Artifacts[position] = &nativeGSArtifact{
			Name: "旧", Set: "旧套", Level: 20, Star: 5,
			Main:  nativeGSArtiLine{Key: "atk", Value: 46.6},
			Attrs: []nativeGSArtiLine{{Key: "cpct", Value: 3.9}},
		}
	}
	applyNativeGSArtifactSet(profile, set)
	for position := 1; position <= 5; position++ {
		artifact := profile.Artifacts[position]
		if artifact.Set != "新套" || !strings.HasPrefix(artifact.Name, "新") {
			t.Errorf("position %d = %+v", position, artifact)
		}
		if artifact.Level != 20 || artifact.Main.Key != "atk" || len(artifact.Attrs) != 1 {
			t.Errorf("position %d lost main/sub stats: %+v", position, artifact)
		}
	}
}

func TestApplyNativeSRChangeSwapsRelicSetAndLightCone(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeNativeGSTestFile(t, root, "meta-sr/weapon/毁灭/测试光锥/data.json", `{
		"name":"测试光锥","type":"毁灭","star":5,
		"growAttr":{"hp":100,"atk":20,"def":10},
		"attr":{"0":{"attrs":{"hp":100,"atk":20,"def":10}},"7":{"attrs":{"hp":200,"atk":40,"def":20}}}
	}`)
	resources := &nativeSRResources{
		root: filepath.Join(root, "plugins", "miao-plugin", "resources"),
		char: nativeSRCharacter{
			Name: "测试角色", Elem: "fire", Weapon: "毁灭",
			Attr: nativeSRLevelAttrs{"7": {Attrs: map[string]float64{"hp": 1000, "atk": 100, "def": 100}}},
		},
		weapons: map[string]nativeSRWeaponSummary{
			"77": {Name: "旧光锥", Type: "毁灭", Star: 4, Abbr: "旧"},
			"78": {Name: "测试光锥", Type: "毁灭", Star: 5, Abbr: "测"},
		},
		artifactSets: map[string]nativeSRArtifactSet{
			"新套": {
				Name: "新套",
				Idxs: map[string]nativeSRArtifactPiece{
					"1": {Name: "新头", Set: "新套", Idx: "1"},
					"2": {Name: "新手", Set: "新套", Idx: "2"},
					"3": {Name: "新衣", Set: "新套", Idx: "3"},
					"4": {Name: "新鞋", Set: "新套", Idx: "4"},
					"5": {Name: "新球", Set: "新套", Idx: "5"},
					"6": {Name: "新绳", Set: "新套", Idx: "6"},
				},
			},
		},
	}
	avatar := nativeSRAvatar{Level: 80, Promotion: 7}
	avatar.Equipment.TID = 77
	avatar.Equipment.Level = 80
	avatar.Equipment.Promotion = 7
	avatar.Equipment.Rank = 1
	profile := &nativeSRProfile{
		resources: resources,
		avatar:    avatar,
		talent:    map[string]any{},
		talentLv:  map[string]int{},
		relics:    map[int]*nativeSRRelic{},
		setCounts: map[string]int{},
	}
	for index := 1; index <= 6; index++ {
		profile.relics[index] = &nativeSRRelic{
			Level: 15, Star: 5,
			Piece: nativeSRArtifactPiece{Name: "旧", Set: "旧套", Idx: fmt.Sprint(index)},
			Main:  nativeSRAffix{Key: "atk", Value: 10},
		}
	}
	change := &ProfileChange{Tokens: []string{"新套"}}
	if err := applyNativeSRChange(profile, change); err != nil {
		t.Fatalf("apply relic set: %v", err)
	}
	if profile.setCounts["新套"] != 6 || len(profile.setOrder) != 1 {
		t.Fatalf("set counts = %#v order=%#v", profile.setCounts, profile.setOrder)
	}
	for index := 1; index <= 6; index++ {
		if profile.relics[index].Piece.Set != "新套" || profile.relics[index].Main.Key != "atk" {
			t.Errorf("relic %d = %+v", index, profile.relics[index])
		}
	}

	weaponChange := &ProfileChange{Tokens: []string{"测试光锥"}}
	if err := applyNativeSRChange(profile, weaponChange); err != nil {
		t.Fatalf("apply light cone: %v", err)
	}
	if profile.avatar.Equipment.TID != 78 || profile.weapon == nil || profile.weapon["name"] != "测试光锥" {
		t.Fatalf("weapon = %#v equipment=%+v", profile.weapon, profile.avatar.Equipment)
	}
	if profile.attr == nil {
		t.Fatal("attribute calculation did not run")
	}
}

func TestApplyNativeSRChangeUpdatesTalent(t *testing.T) {
	t.Parallel()
	resources := &nativeSRResources{
		char: nativeSRCharacter{
			Name: "测试角色", Elem: "fire", Weapon: "毁灭",
			Attr: nativeSRLevelAttrs{"0": {}},
		},
	}
	profile := &nativeSRProfile{
		resources: resources,
		avatar:    nativeSRAvatar{Level: 80},
		talent: map[string]any{
			"a": map[string]any{"level": 1, "original": 1},
			"e": map[string]any{"level": 1, "original": 1},
			"t": map[string]any{"level": 1, "original": 1},
			"q": map[string]any{"level": 1, "original": 1},
		},
		talentLv:  map[string]int{"a": 1, "e": 1, "t": 1, "q": 1},
		setCounts: map[string]int{},
	}
	change := &ProfileChange{Talent: map[string]int{"a": 10, "e": 9, "t": 8, "q": 7}}
	if err := applyNativeSRChange(profile, change); err != nil {
		t.Fatalf("apply talent: %v", err)
	}
	for key, want := range change.Talent {
		if profile.talentLv[key] != want {
			t.Errorf("talentLv[%q] = %d, want %d", key, profile.talentLv[key], want)
		}
	}
}

func TestProfilePluginChangeYieldsToHigherPriority(t *testing.T) {
	root := writeProfilePluginResources(t)
	provider := &profileTestProvider{data: map[string]any{"data": map[string]any{"name": "胡桃"}}}
	instance := New(Options{Provider: provider, ResourceRoot: root, CacheTTL: time.Hour}).(*plugin)
	router := &profileTestRouter{}
	if err := instance.Register(router); err != nil {
		t.Fatal(err)
	}
	if err := instance.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	sender := &profileTestSender{}
	ctx := &sdk.Context{
		Event:    &sdk.Event{SelfID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group", Message: []sdk.Segment{sdk.Text("#胡桃换护摩100000000")}},
		Runtime:  sdk.RuntimeContext{AccountID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group"},
		Sender:   sender,
		Render:   &profileTestRenderer{},
		Store:    &profileTestStore{},
		Commands: profileChangeTestArbiter{higher: true},
	}
	result, err := router.handlers["miao.profile.detail"](context.Background(), ctx)
	if err != nil || result != sdk.Next {
		t.Fatalf("result=%v err=%v, want Next", result, err)
	}
	if len(provider.calls) != 0 || len(sender.outgoing) != 0 {
		t.Fatalf("provider calls=%d replies=%d", len(provider.calls), len(sender.outgoing))
	}
}

type profileChangeTestArbiter struct {
	higher bool
}

func (a profileChangeTestArbiter) ClaimsText(string) bool           { return false }
func (a profileChangeTestArbiter) ClaimsLiteral(string) bool        { return false }
func (a profileChangeTestArbiter) ClaimsHigherPriority(string) bool { return a.higher }

type profileChangeTestProvider struct {
	data        map[string]any
	renderCalls int
	requests    []Request
}

func (p *profileChangeTestProvider) Profile(context.Context, Request) (map[string]any, error) {
	return p.data, nil
}

func (p *profileChangeTestProvider) FetchProfileRaw(context.Context, Request) (rawProfilePayload, error) {
	return rawProfilePayload{Source: "mgg", Game: "gs", Raw: []byte(`{"uid":100000000}`)}, nil
}

func (p *profileChangeTestProvider) RenderProfileRaw(_ context.Context, request Request, _ rawProfilePayload) (map[string]any, error) {
	p.renderCalls++
	p.requests = append(p.requests, request)
	return p.data, nil
}

func profileChangeTestData() map[string]any {
	return map[string]any{
		"uid": "100000000", "game": "gs", "elem": "pyro",
		"data": map[string]any{
			"name": "胡桃", "abbr": "胡", "cons": 0, "level": 90,
			"dataSource": "面板变换", "updateTime": "12-04 12:00",
			"imgs": map[string]any{
				"icon": "/common/icon.webp", "face": "/common/icon.webp",
				"splash": "/common/icon.webp", "qFace": "/common/icon.webp",
			},
			"costumeSplash": "/common/icon.webp",
			"weapon": map[string]any{
				"name": "护摩", "level": 90, "star": 5, "affix": 1,
				"img": "/common/icon.webp", "attrs": map[string]any{"atkBase": "100.0"},
			},
		},
		"attr": map[string]any{"hp": "1,000", "atk": "100.0"},
	}
}

func TestProfilePluginChangeTextFallback(t *testing.T) {
	root := writeProfilePluginResources(t)
	provider := &profileChangeTestProvider{data: profileChangeTestData()}
	instance := New(Options{Provider: provider, ResourceRoot: root, CacheTTL: time.Hour}).(*plugin)
	router := &profileTestRouter{}
	if err := instance.Register(router); err != nil {
		t.Fatal(err)
	}
	if err := instance.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	sender := &profileTestSender{}
	ctx := &sdk.Context{
		Event:   &sdk.Event{SelfID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group", Message: []sdk.Segment{sdk.Text("#胡桃换护摩100000000")}},
		Runtime: sdk.RuntimeContext{AccountID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group"},
		Sender:  sender, Render: profileFailingRenderer{}, Store: &profileTestStore{},
	}
	result, err := router.handlers["miao.profile.detail"](context.Background(), ctx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("result=%v err=%v", result, err)
	}
	if provider.renderCalls != 1 {
		t.Fatalf("render calls = %d", provider.renderCalls)
	}
	if request := provider.requests[0]; request.Change == nil || request.Name != "胡桃" || request.Game != "gs" {
		t.Fatalf("provider request = %+v", request)
	}
	if len(sender.outgoing) != 1 || len(sender.outgoing[0].Message) != 1 || sender.outgoing[0].Message[0].Type != "text" {
		t.Fatalf("outgoing = %#v", sender.outgoing)
	}
	text, _ := sender.outgoing[0].Message[0].Data["text"].(string)
	if !strings.Contains(text, "模拟换配装") || !strings.Contains(text, "护摩") {
		t.Fatalf("fallback text = %q", text)
	}
}

func TestProfilePluginChangeImageCacheIsIsolatedFromNormalDetail(t *testing.T) {
	root := writeProfilePluginResources(t)
	provider := &profileChangeTestProvider{data: profileChangeTestData()}
	instance := New(Options{Provider: provider, ResourceRoot: root, CacheTTL: time.Hour}).(*plugin)
	router := &profileTestRouter{}
	if err := instance.Register(router); err != nil {
		t.Fatal(err)
	}
	if err := instance.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	store := &profileTestStore{}
	renderer := &profileTestRenderer{}
	sender := &profileTestSender{}
	newContext := func(text string) *sdk.Context {
		return &sdk.Context{
			Event:   &sdk.Event{SelfID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group", Message: []sdk.Segment{sdk.Text(text)}},
			Runtime: sdk.RuntimeContext{AccountID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group"},
			Sender:  sender, Render: renderer, Store: store,
		}
	}
	for call := 0; call < 2; call++ {
		result, err := router.handlers["miao.profile.detail"](context.Background(), newContext("#胡桃换护摩100000000"))
		if err != nil || result != sdk.Stop {
			t.Fatalf("change call %d result=%v err=%v", call, result, err)
		}
	}
	if provider.renderCalls != 1 {
		t.Fatalf("provider render calls = %d, want one cold load and one image cache hit", provider.renderCalls)
	}
	if len(renderer.requests) != 1 {
		t.Fatalf("render calls = %d, want one cold render", len(renderer.requests))
	}
	normalRequest := Request{Game: "gs", UID: "100000000", Name: "胡桃", Mode: "profile"}
	changeRequest := Request{
		Game: "gs", UID: "100000000", Name: "胡桃", Mode: "profile",
		Change: &ProfileChange{Tokens: []string{"护摩"}},
	}
	if profileDetailCardKey(normalRequest, "gen") == profileChangeCardKey(changeRequest, "gen") {
		t.Fatal("normal detail key equals change key")
	}
}
