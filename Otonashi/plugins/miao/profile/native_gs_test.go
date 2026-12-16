package profile

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestRenderNativeGenshinLiveEvidence(t *testing.T) {
	evidence := os.Getenv("MIAO_LIVE_EVIDENCE")
	if evidence == "" {
		t.Skip("set MIAO_LIVE_EVIDENCE to compare native conversion with live render data")
	}
	resourceRoot := os.Getenv("MIAO_TRSS_ROOT")
	if resourceRoot == "" {
		t.Skip("set MIAO_TRSS_ROOT to the root containing plugins/miao-plugin/resources")
	}

	for _, testCase := range []struct {
		name   string
		source string
	}{
		{name: "gs-minigg", source: "mgg"},
		{name: "gs-enka", source: "enka"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			raw := readNativeGSTestJSON(t, filepath.Join(evidence, "raw", testCase.name+".json"))
			expected := readNativeGSTestJSON(t, filepath.Join(evidence, "render-data", testCase.name+".json"))
			expectedData := nativeGSTestObject(t, expected, "data")
			updateTime, ok := expectedData["updateTime"].(string)
			if !ok {
				t.Fatalf("expected data.updateTime = %#v", expectedData["updateTime"])
			}
			location := time.FixedZone("Asia/Shanghai", 8*60*60)
			now, err := time.ParseInLocation("2006-01-02 15:04", "2026-"+updateTime, location)
			if err != nil {
				t.Fatalf("parse expected updateTime: %v", err)
			}

			restoreRandom := nativeGSRandomIndex
			t.Cleanup(func() { nativeGSRandomIndex = restoreRandom })
			nativeGSRandomIndex = nativeGSFixedSplashIndex(t, resourceRoot, expectedData)

			uid, _ := expected["uid"].(string)
			name, _ := expectedData["name"].(string)
			rawJSON, err := json.Marshal(raw)
			if err != nil {
				t.Fatal(err)
			}
			actual, err := renderNativeGenshin(rawJSON, testCase.source, Request{
				Name: name, UID: uid, Mode: "profile", Game: "gs",
			}, resourceRoot, now)
			if err != nil {
				t.Fatalf("renderNativeGenshin: %v", err)
			}

			for _, field := range []string{
				"uid", "game", "data", "attr", "elem", "hsr_paths", "dmgCalc",
				"artisDetail", "artisKeyTitle", "bodyClass", "mode", "wCfg", "changeProfile",
			} {
				t.Run(field, func(t *testing.T) {
					nativeGSAssertJSONEqual(t, field, expected[field], actual[field])
				})
			}
		})
	}
}

func TestRenderNativeGenshinSyntheticResources(t *testing.T) {
	root := t.TempDir()
	writeNativeGSTestFile(t, root, "meta-gs/character/测试角色/data.json", `{
		"id": 90000001, "name": "测试角色", "abbr": "测试", "elem": "electro", "weapon": "polearm",
		"baseAttr": {"hp": 2000, "atk": 100, "def": 120},
		"talentId": {"1": "a", "2": "e", "3": "q"},
		"talentCons": {"a": 0, "e": 5, "q": 3},
		"attr": {"keys": ["hpBase", "atkBase", "defBase", "recharge"], "details": {
			"1": [1000, 50, 60, 0], "20": [2000, 100, 120, 0]
		}}
	}`)
	writeNativeGSTestFile(t, root, "meta-gs/weapon/polearm/data.json", `{
		"77": {"id": 77, "name": "测试武器", "star": 4}
	}`)
	writeNativeGSTestFile(t, root, "meta-gs/weapon/polearm/测试武器/data.json", `{
		"id": 77, "name": "测试武器", "star": 4,
		"attr": {"atk": {"1": 100, "20": 200}, "bonusKey": "recharge", "bonusData": {"1": 0, "20": 10}},
		"affixData": {"text": "测试$[0]效果", "datas": {"0": ["甲%", "乙%"]}}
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
	actual, err := renderNativeGenshin(raw, "mgg", Request{Name: "测试角色", UID: "42", Mode: "profile"}, root, now)
	if err != nil {
		t.Fatalf("renderNativeGenshin: %v", err)
	}
	if actual["uid"] != "42" || actual["game"] != "gs" || actual["mode"] != "profile" {
		t.Fatalf("identity fields = %#v", actual)
	}
	data := nativeGSTestObject(t, actual, "data")
	if data["name"] != "测试角色" || data["dataSource"] != "MiniGG-Api" || data["updateTime"] != "12-01 08:09" {
		t.Fatalf("data = %#v", data)
	}
	attr := nativeGSTestObject(t, actual, "attr")
	for key, expected := range map[string]string{
		"hp": "2,000", "atk": "300.0", "atkBase": "300.0", "recharge": "110.0%", "cpct": "5.0%", "cdmg": "50.0%",
	} {
		if attr[key] != expected {
			t.Errorf("attr[%q] = %#v, want %q", key, attr[key], expected)
		}
	}
	weapon := nativeGSTestObject(t, data, "weapon")
	if weapon["affix"] != 2 || weapon["name"] != "测试武器" {
		t.Fatalf("weapon = %#v", weapon)
	}
	weaponAttrs := nativeGSTestObject(t, weapon, "attrs")
	if weaponAttrs["atkBase"] != "200.0" || weaponAttrs["recharge"] != "10.0%" {
		t.Fatalf("weapon.attrs = %#v", weaponAttrs)
	}

	splash, _ := data["costumeSplash"].(string)
	legalSplashes := map[string]bool{}
	for _, filename := range []string{"测试角色.webp", "测试角色10.webp", "测试角色2.webp"} {
		legalSplashes["profile/normal-character/测试角色/"+url.PathEscape(filename)] = true
	}
	if !legalSplashes[splash] {
		t.Errorf("costumeSplash %q is not one of the enumerated resources %#v", splash, legalSplashes)
	}

	artis, err := renderNativeGenshin(raw, "mgg", Request{Name: "测试角色", UID: "42", Mode: "artis"}, root, now)
	if err != nil {
		t.Fatalf("renderNativeGenshin artis: %v", err)
	}
	if artis["mode"] != "artis" || artis["artisDetail"] == nil {
		t.Fatalf("artis render data = %#v", artis)
	}
}

func TestNativeGSSplashSelectionOrderAndInjectedIndexes(t *testing.T) {
	root := t.TempDir()
	for _, filename := range []string{"角色2.webp", "角色.webp", "角色10.webp", "忽略.PNG", "说明.txt"} {
		writeNativeGSTestFile(t, root, "profile/normal-character/角色/"+filename, filename)
	}
	character := &nativeGSCharacter{Name: "角色"}
	profile := &nativeGSProfile{Character: character, Talent: map[string]nativeGSTalent{
		"a": {Original: 1}, "e": {Original: 1}, "q": {Original: 1},
	}}
	var got []string
	restoreRandom := nativeGSRandomIndex
	t.Cleanup(func() { nativeGSRandomIndex = restoreRandom })
	indexes := []int{0, 1, 2, 0, 2, 1}
	for _, index := range indexes {
		nativeGSRandomIndex = func(int) int { return index }
		splash, err := nativeGSCostumeSplash(profile, filepath.Join(root, "plugins", "miao-plugin", "resources"))
		if err != nil {
			t.Fatalf("nativeGSCostumeSplash: %v", err)
		}
		got = append(got, splash)
	}
	wantNames := []string{"角色.webp", "角色10.webp", "角色2.webp"}
	for call, splash := range got {
		want := "profile/normal-character/角色/" + nativeGSEncodeURIComponent(wantNames[indexes[call]])
		if splash != want {
			t.Errorf("selection %d = %q, want %q", call, splash, want)
		}
	}
}

func TestRenderNativeGenshinRejectsInvalidInput(t *testing.T) {
	now := time.Date(2026, time.January, 2, 3, 4, 0, 0, time.UTC)
	for _, testCase := range []struct {
		name   string
		raw    string
		source string
	}{
		{name: "json", raw: `{`, source: "mgg"},
		{name: "source", raw: `{}`, source: "unknown"},
		{name: "avatar", raw: `{"avatarInfoList":[]}`, source: "enka"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := renderNativeGenshin([]byte(testCase.raw), testCase.source, Request{Name: "不存在", UID: "7"}, t.TempDir(), now); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func nativeGSFixedSplashIndex(t *testing.T, resourceRoot string, data map[string]any) func(int) int {
	t.Helper()
	splash, _ := data["costumeSplash"].(string)
	if splash == "" {
		t.Fatal("live evidence has no costumeSplash")
	}
	directory, filename := filepath.Split(filepath.FromSlash(splash))
	decoded, err := url.PathUnescape(filename)
	if err != nil {
		t.Fatalf("decode expected splash: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(resourceRoot, "plugins", "miao-plugin", "resources", directory))
	if err != nil {
		t.Fatalf("enumerate expected splash directory: %v", err)
	}
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() && (strings.HasSuffix(name, ".png") || strings.HasSuffix(name, ".webp")) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for index, name := range names {
		if name == decoded {
			return func(length int) int {
				if index >= length {
					t.Fatalf("fixed splash index %d exceeds candidate count %d", index, length)
				}
				return index
			}
		}
	}
	t.Fatalf("expected splash %q is absent from %q", decoded, directory)
	return nil
}

func readNativeGSTestJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	if err := json.Unmarshal(content, &value); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return value
}

func nativeGSTestObject(t *testing.T, object map[string]any, key string) map[string]any {
	t.Helper()
	value, ok := object[key].(map[string]any)
	if !ok {
		t.Fatalf("%s = %#v, want object", key, object[key])
	}
	return value
}

func nativeGSAssertJSONEqual(t *testing.T, path string, expected, actual any) {
	t.Helper()
	expected = nativeGSNormalizeJSON(t, expected)
	actual = nativeGSNormalizeJSON(t, actual)
	if !reflect.DeepEqual(expected, actual) {
		expectedJSON, _ := json.MarshalIndent(expected, "", "  ")
		actualJSON, _ := json.MarshalIndent(actual, "", "  ")
		t.Errorf("%s mismatch\nexpected:\n%s\nactual:\n%s\nfirst difference: %s", path, expectedJSON, actualJSON, nativeGSFirstDifference(path, expected, actual))
	}
}

func nativeGSNormalizeJSON(t *testing.T, value any) any {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("normalize JSON: %v", err)
	}
	var normalized any
	if err := json.Unmarshal(encoded, &normalized); err != nil {
		t.Fatalf("normalize JSON: %v", err)
	}
	return normalized
}

func nativeGSFirstDifference(path string, expected, actual any) string {
	switch expected := expected.(type) {
	case map[string]any:
		actual, ok := actual.(map[string]any)
		if !ok {
			return fmt.Sprintf("%s: expected object, got %T", path, actual)
		}
		for key, value := range expected {
			other, exists := actual[key]
			if !exists {
				return path + "." + key + ": missing"
			}
			if !reflect.DeepEqual(value, other) {
				return nativeGSFirstDifference(path+"."+key, value, other)
			}
		}
		for key := range actual {
			if _, exists := expected[key]; !exists {
				return path + "." + key + ": unexpected"
			}
		}
	case []any:
		actual, ok := actual.([]any)
		if !ok {
			return fmt.Sprintf("%s: expected array, got %T", path, actual)
		}
		if len(expected) != len(actual) {
			return fmt.Sprintf("%s: lengths %d and %d", path, len(expected), len(actual))
		}
		for index := range expected {
			if !reflect.DeepEqual(expected[index], actual[index]) {
				return nativeGSFirstDifference(fmt.Sprintf("%s[%d]", path, index), expected[index], actual[index])
			}
		}
	default:
		return fmt.Sprintf("%s: expected %#v, got %#v", path, expected, actual)
	}
	return path + ": differs"
}

func writeNativeGSTestFile(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, "plugins", "miao-plugin", "resources", filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
