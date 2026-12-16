package profile

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func nativeCardViewFixture() map[string]any {
	line := func(key, value string) map[string]any {
		return map[string]any{"key": key, "value": value, "upNum": 1, "eff": "1.0", "mark": "10"}
	}
	artis := map[string]any{}
	for position := 1; position <= 5; position++ {
		artis[fmt.Sprint(position)] = map[string]any{
			"name": fmt.Sprintf("装备%d", position), "set": "绝缘之旗印", "img": fmt.Sprintf("meta-gs/artifact/imgs/绝缘之旗印/%d.webp", position),
			"level": 20, "main": line("hp", "4,778"), "attrs": []any{line("cpct", "3.9%"), line("cdmg", "7.8%"), line("recharge", "5.8%"), line("atk", "4.7%")},
			"mark": "42.0", "markClass": "SS",
		}
	}
	return map[string]any{
		"uid": "100000001", "game": "gs", "mode": "dmg", "elem": "electro",
		"data": map[string]any{
			"name": "雷电将军", "abbr": "雷神", "cons": 2, "level": 90,
			"dataSource": "MiniGG-Api", "updateTime": "12-02 11:20",
			"costumeSplash": "profile/normal-character/雷电将军/%E9%9B%B7%E7%94%B5%E5%B0%86%E5%86%9B.webp",
			"imgs":          map[string]any{"face": "/meta-gs/character/雷电将军/imgs/face.webp", "splash": "/meta-gs/character/雷电将军/imgs/splash.webp"},
			"weapon":        map[string]any{"name": "薙草之稻光", "level": 90, "affix": 1, "img": "meta-gs/weapon/polearm/薙草之稻光/icon.webp"},
			"talent":        map[string]any{"a": map[string]any{"level": 10, "original": 10}, "e": map[string]any{"level": 10, "original": 10}, "q": map[string]any{"level": 13, "original": 10}},
		},
		"attr": map[string]any{
			"hp": "18,795", "atk": "1,504.5", "def": "894.4", "mastery": "76.9",
			"cpct": "65.5%", "cdmg": "114.5%", "recharge": "286.5%", "dmg": "46.6%",
		},
		"dmgCalc": map[string]any{
			"ret": []any{
				map[string]any{"title": "零愿力Q首刀", "dmg": "32,404", "avg": "26,430"},
				map[string]any{"title": "满愿力Q首刀", "dmg": "51,269", "avg": "41,816"},
			},
			"msg": []any{"梦想真说：Q满愿力获得420.0%大招倍率加成"},
		},
		"artisDetail": map[string]any{
			"classTitle": "雷神-通用", "artis": artis, "mark": "210.0", "markClass": "ACE",
			"sets": map[string]any{"绝缘之旗印": 4}, "names": []any{"绝缘之旗印"}, "imgs": []any{"meta-gs/artifact/imgs/绝缘之旗印/1.webp"},
		},
		"artisKeyTitle": map[string]any{"hp": "生命值", "atk": "攻击力", "cpct": "暴击率", "cdmg": "暴击伤害", "recharge": "元素充能"},
	}
}

func cachedNativeCardMap(t *testing.T, data map[string]any) map[string]any {
	t.Helper()
	encoded, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

func TestParseNativeProfileViewUsesTypedSortedModel(t *testing.T) {
	view, err := parseNativeProfileView(cachedNativeCardMap(t, nativeCardViewFixture()), 2)
	if err != nil {
		t.Fatal(err)
	}
	if view.UID != "100000001" || view.Name != "雷电将军" || view.Level != 90 || view.Cons != 2 || view.Mode != "dmg" {
		t.Fatalf("identity = %+v", view)
	}
	if view.Weapon.Name != "薙草之稻光" || view.Weapon.Level != 90 || view.Weapon.Affix != 1 {
		t.Fatalf("weapon = %+v", view.Weapon)
	}
	if len(view.Attributes) != 8 || view.Attributes[4].Label != "暴击率" || view.Attributes[4].Value != "65.5%" {
		t.Fatalf("attributes = %+v", view.Attributes)
	}
	if len(view.Talents) != 3 || view.Talents[2].Label != "元素爆发" || view.Talents[2].Level != 13 {
		t.Fatalf("talents = %+v", view.Talents)
	}
	if view.Artis.Mark != "210.0" || view.Artis.MarkClass != "ACE" || len(view.Artis.Sets) != 1 || view.Artis.Sets[0].Count != 4 {
		t.Fatalf("artis summary = %+v", view.Artis)
	}
	if len(view.Artis.Pieces) != 5 || view.Artis.Pieces[0].PositionName != "生之花" || view.Artis.Pieces[4].PositionName != "理之冠" {
		t.Fatalf("artis pieces = %+v", view.Artis.Pieces)
	}
	if got := view.Artis.Pieces[0].Lines; len(got) != 4 || got[0].Label != "暴击率" || got[0].Value != "3.9%" {
		t.Fatalf("artifact lines = %+v", got)
	}
	if len(view.Damage) != 2 || view.Damage[0].Active || !view.Damage[1].Active || view.Damage[1].Average != "41,816" {
		t.Fatalf("damage = %+v", view.Damage)
	}
	if len(view.DamageNotes) != 1 || !strings.Contains(view.DamageNotes[0], "420.0%") {
		t.Fatalf("damage notes = %+v", view.DamageNotes)
	}
}

func TestParseNativeProfileViewAcceptsMissingDamageCalculation(t *testing.T) {
	data := nativeCardViewFixture()
	data["dmgCalc"] = false
	view, err := parseNativeProfileView(cachedNativeCardMap(t, data), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Damage) != 0 || len(view.DamageNotes) != 0 {
		t.Fatalf("damage = %+v / %+v", view.Damage, view.DamageNotes)
	}
}

func TestParseNativeProfileListViewUsesCachedBooleansAndNumbers(t *testing.T) {
	data := cachedNativeCardMap(t, map[string]any{
		"uid": "100000002", "servName": "Mihomo", "elem": "sr",
		"chars": []any{
			map[string]any{"id": 1407, "name": "遐蝶", "abbr": "遐蝶", "face": "/meta-sr/character/遐蝶/imgs/face.webp", "star": 5, "level": 80, "cons": 2, "isNew": 1},
			map[string]any{"id": 1006, "name": "银狼", "abbr": "银狼", "face": "/meta-sr/character/银狼/imgs/face-q.webp", "star": 5, "level": 80, "cons": 0, "isNew": 0},
		},
	})
	view, err := parseNativeProfileListView(data)
	if err != nil {
		t.Fatal(err)
	}
	if view.Game != "sr" || view.Updated != 1 || len(view.Characters) != 2 || !view.Characters[0].IsNew || view.Characters[1].IsNew {
		t.Fatalf("profile list = %+v", view)
	}
	if view.Characters[0].Cons != 2 || view.Characters[0].Star != 5 || view.Characters[0].Face != "/meta-sr/character/遐蝶/imgs/face.webp" {
		t.Fatalf("first character = %+v", view.Characters[0])
	}
}

func TestNativeAssetCacheContainsPathsAndClears(t *testing.T) {
	root := t.TempDir()
	resources := filepath.Join(root, "plugins", "miao-plugin", "resources")
	path := filepath.Join(resources, "meta-gs", "character", "雷电将军", "imgs", "face.webp")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("webp-fixture"), 0o644); err != nil {
		t.Fatal(err)
	}
	cache := newNativeAssetCache()
	ref := "/meta-gs/character/%E9%9B%B7%E7%94%B5%E5%B0%86%E5%86%9B/imgs/face.webp"
	uri, err := cache.URI(root, ref)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(uri, "data:image/webp;base64,") {
		t.Fatalf("URI = %q", uri)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	cached, err := cache.URI(root, ref)
	if err != nil || cached != uri {
		t.Fatalf("cached URI error=%v equal=%v", err, cached == uri)
	}
	cache.Clear()
	if _, err := cache.URI(root, ref); err == nil {
		t.Fatal("Clear retained the removed asset")
	}
}

func TestNativeAssetCacheRejectsEscapeTypeAndOversize(t *testing.T) {
	root := t.TempDir()
	cache := newNativeAssetCache()
	for _, ref := range []string{"../outside.webp", "/../outside.webp", "%2E%2E/outside.webp", "https://example.com/face.webp", "meta-gs/character/data.json"} {
		if _, err := cache.URI(root, ref); err == nil {
			t.Errorf("URI(%q) was accepted", ref)
		}
	}
	path := filepath.Join(root, "plugins", "miao-plugin", "resources", "meta-gs", "oversize.png")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, maxNativeAssetBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.URI(root, "meta-gs/oversize.png"); err == nil {
		t.Fatal("oversize asset was accepted")
	}
}

func TestNativeAssetScalesOversizedPNGTo1400(t *testing.T) {
	root := t.TempDir()
	resources := filepath.Join(root, "plugins", "miao-plugin", "resources")
	path := filepath.Join(resources, "meta-gs", "character", "雷电将军", "imgs", "splash.png")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	source := image.NewNRGBA(image.Rect(0, 0, 1800, 1200))
	for y := 0; y < 1200; y++ {
		for x := 0; x < 1800; x++ {
			source.SetNRGBA(x, y, color.NRGBA{R: uint8(x % 251), G: uint8(y % 241), B: 80, A: 255})
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, source); err != nil {
		t.Fatal(err)
	}
	if encoded.Len() > maxNativeAssetBytes {
		t.Fatalf("fixture is %d bytes, over the asset budget", encoded.Len())
	}
	if err := os.WriteFile(path, encoded.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	cache := newNativeAssetCache()
	uri, err := cache.URI(root, "meta-gs/character/雷电将军/imgs/splash.png")
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "data:image/png;base64,"
	if !strings.HasPrefix(uri, prefix) {
		t.Fatalf("scaled asset kept an unexpected URI prefix: %.32s", uri)
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(uri, prefix))
	if err != nil {
		t.Fatal(err)
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(decoded))
	if err != nil {
		t.Fatal(err)
	}
	if config.Width != nativeAssetMaxDimension || config.Height >= config.Width {
		t.Fatalf("scaled asset dimensions = %dx%d", config.Width, config.Height)
	}
	if len(decoded) >= encoded.Len() {
		t.Fatalf("scaled asset is not smaller: %d >= %d", len(decoded), encoded.Len())
	}
}

func TestProfileStartDoesNotRequireLegacyTemplates(t *testing.T) {
	root := t.TempDir()
	writePublicCharacterCatalog(t, root, "gs", `{"10000052":{"name":"雷电将军"}}`)
	writePublicCharacterCatalog(t, root, "sr", `{"1407":{"name":"遐蝶"}}`)
	instance := New(Options{Provider: &profileTestProvider{data: map[string]any{}}, ResourceRoot: root})
	if err := instance.Start(context.Background()); err != nil {
		t.Fatalf("Start required legacy templates: %v", err)
	}
}
