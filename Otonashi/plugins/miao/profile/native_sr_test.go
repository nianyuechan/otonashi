package profile

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRenderNativeStarRailOfflineProfile(t *testing.T) {
	root := writeNativeSRTestResources(t)
	raw := []byte(`{"detailInfo":{"uid":42,"avatarDetailList":[{"avatarId":9001,"level":2,"promotion":6,"rank":0,"skillTreeList":[{"pointId":9001001,"level":2},{"pointId":9001002,"level":3},{"pointId":9001201,"level":1},{"pointId":9001101,"level":1}]}]}}`)
	now := time.Date(2026, time.December, 1, 6, 7, 0, 0, time.Local)
	got, err := renderNativeStarRail(raw, "homo", Request{Name: "测试", UID: "42", Mode: "profile"}, root, now)
	if err != nil {
		t.Fatalf("renderNativeStarRail: %v", err)
	}
	if got["uid"] != "42" || got["save_id"] != "42" || got["game"] != "sr" || got["mode"] != "profile" {
		t.Fatalf("basic render data = %#v", got)
	}
	if got["elem"] != "量子" || got["hsr_paths"] != "记忆" || got["bodyClass"] != "char-测试" {
		t.Fatalf("character render data = %#v", got)
	}
	if value, ok := got["changeProfile"]; !ok || value != nil {
		t.Fatalf("changeProfile = %#v, present=%v", value, ok)
	}
	data := nativeSRTestMap(t, got["data"])
	if data["name"] != "测试" || data["dataSource"] != "Mihomo" || data["updateTime"] != "12-01 06:07" {
		t.Fatalf("data = %#v", data)
	}
	if data["costumeSplash"] != "meta-sr/character/测试/imgs/splash.webp" {
		t.Fatalf("costumeSplash = %#v", data["costumeSplash"])
	}
	talent := nativeSRTestMap(t, data["talent"])
	a := nativeSRTestMap(t, talent["a"])
	e := nativeSRTestMap(t, talent["e"])
	if a["level"] != 2 || a["original"] != 2 || e["level"] != 3 || e["original"] != 3 {
		t.Fatalf("talent = %#v", talent)
	}
	attrs := nativeSRTestMap(t, got["attr"])
	for key, want := range map[string]any{
		"hp": "110", "hpBase": "110", "hpPlus": "0",
		"atk": "22.0", "atkBase": "22.0", "atkPlus": "0.0",
		"def": "11.0", "speed": "100.0", "cpct": "7.5%", "cpctBase": "5.0%", "cpctPlus": "2.5%",
		"cdmg": "50.0%", "dmg": "0.0%", "joy": "0.0%",
	} {
		if attrs[key] != want {
			t.Errorf("attr[%s] = %#v, want %#v", key, attrs[key], want)
		}
	}
	treeData, ok := data["treeData"].([]any)
	if !ok || len(treeData) != 9 {
		t.Fatalf("treeData = %#v", data["treeData"])
	}
	first := nativeSRTestMap(t, treeData[0].([]any)[0])
	third := nativeSRTestMap(t, treeData[2])
	if first["value"] != 1 || third["value"] != 1 || third["type"] != "talent" {
		t.Fatalf("lit tree data = %#v / %#v", first, third)
	}
	if weapon := nativeSRTestMap(t, data["weapon"]); len(weapon) != 0 {
		t.Fatalf("weapon = %#v, want empty object", weapon)
	}
	if got["dmgCalc"] != false {
		t.Fatalf("dmgCalc = %#v, want false without a native damage rule", got["dmgCalc"])
	}
	artis := nativeSRTestMap(t, got["artisDetail"])
	if artis["classTitle"] != "测试-通用" || artis["mark"] != "0.0" || artis["markClass"] != "D" {
		t.Fatalf("artisDetail = %#v", artis)
	}
	allAttr, ok := artis["allAttr"].([]any)
	if !ok || len(allAttr) != 9 {
		t.Fatalf("allAttr = %#v, want nine display slots", artis["allAttr"])
	}
}

func TestRenderNativeStarRailRejectsInvalidInput(t *testing.T) {
	root := writeNativeSRTestResources(t)
	now := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.Local)
	for _, test := range []struct {
		name    string
		raw     string
		source  string
		request Request
	}{
		{name: "malformed json", raw: `{`, source: "homo", request: Request{Name: "测试", UID: "42"}},
		{name: "unsupported source", raw: `{}`, source: "other", request: Request{Name: "测试", UID: "42"}},
		{name: "missing detail", raw: `{}`, source: "homo", request: Request{Name: "测试", UID: "42"}},
		{name: "unknown character", raw: `{"detailInfo":{}}`, source: "homo", request: Request{Name: "不存在", UID: "42"}},
		{name: "avatar not exposed", raw: `{"detailInfo":{"avatarDetailList":[]}}`, source: "homo", request: Request{Name: "测试", UID: "42"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := renderNativeStarRail([]byte(test.raw), test.source, test.request, root, now); err == nil {
				t.Fatal("renderNativeStarRail returned nil error")
			}
		})
	}
}

func TestRenderNativeStarRailLiveEvidence(t *testing.T) {
	evidence := os.Getenv("MIAO_LIVE_EVIDENCE")
	if evidence == "" {
		t.Skip("set MIAO_LIVE_EVIDENCE to the captured miao-live evidence directory")
	}
	resourceRoot := os.Getenv("MIAO_LIVE_RESOURCE_ROOT")
	if resourceRoot == "" {
		resourceRoot = filepath.Join(evidence, "..", "..", "音无", "mysy2", "mysy2", "home", "SERVER2", "TRSS_AllBot", "TRSS-Yunzai")
	}
	resourceRoot = filepath.Clean(resourceRoot)
	if _, err := os.Stat(filepath.Join(resourceRoot, "plugins", "miao-plugin", "resources", "meta-sr")); err != nil {
		t.Skipf("live miao resources are unavailable: %v", err)
	}
	for _, test := range []struct {
		name   string
		source string
	}{
		{name: "sr-mihomo", source: "homo"},
		{name: "sr-enkahsr", source: "enkaHSR"},
	} {
		t.Run(test.name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(evidence, "raw", test.name+".json"))
			if err != nil {
				t.Fatal(err)
			}
			expected := nativeSRTestReadJSON(t, filepath.Join(evidence, "render-data", test.name+".json"))
			expectedData := nativeSRTestMap(t, expected["data"])
			updateTime, _ := expectedData["updateTime"].(string)
			now, err := time.ParseInLocation("01-02 15:04", updateTime, time.Local)
			if err != nil {
				t.Fatalf("parse expected updateTime %q: %v", updateTime, err)
			}
			request := Request{UID: fmt.Sprint(expected["uid"]), Name: fmt.Sprint(expectedData["name"]), Mode: "profile"}
			got, err := renderNativeStarRail(raw, test.source, request, resourceRoot, now)
			if err != nil {
				t.Fatalf("renderNativeStarRail: %v", err)
			}
			got = nativeSRTestNormalizeJSON(t, got)
			for _, field := range []string{"uid", "game", "data", "attr", "elem", "hsr_paths", "dmgCalc", "artisDetail", "artisKeyTitle", "bodyClass", "mode", "wCfg"} {
				if diff := nativeSRTestDiff(field, expected[field], got[field]); diff != "" {
					t.Errorf("business field mismatch: %s", diff)
				}
			}
			value, ok := got["changeProfile"]
			if !ok {
				t.Error("changeProfile is missing")
			} else if expectedValue, exists := expected["changeProfile"]; exists {
				if diff := nativeSRTestDiff("changeProfile", expectedValue, value); diff != "" {
					t.Error(diff)
				}
			} else if value != nil {
				t.Errorf("changeProfile = %#v, want nil", value)
			}
		})
	}
}

func nativeSRTestReadJSON(t *testing.T, path string) map[string]any {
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

func nativeSRTestNormalizeJSON(t *testing.T, value any) map[string]any {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var normalized map[string]any
	if err := json.Unmarshal(encoded, &normalized); err != nil {
		t.Fatal(err)
	}
	return normalized
}

func nativeSRTestMap(t *testing.T, value any) map[string]any {
	t.Helper()
	if result, ok := value.(map[string]any); ok {
		return result
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	if err := json.Unmarshal(encoded, &result); err != nil {
		t.Fatalf("%T is not an object: %v", value, err)
	}
	return result
}

func nativeSRTestDiff(path string, want, got any) string {
	switch expected := want.(type) {
	case map[string]any:
		actual, ok := got.(map[string]any)
		if !ok {
			return fmt.Sprintf("%s: got %T, want object", path, got)
		}
		keys := make([]string, 0, len(expected)+len(actual))
		seen := map[string]bool{}
		for key := range expected {
			seen[key] = true
			keys = append(keys, key)
		}
		for key := range actual {
			if !seen[key] {
				keys = append(keys, key)
			}
		}
		sort.Strings(keys)
		for _, key := range keys {
			expectedValue, expectedOK := expected[key]
			actualValue, actualOK := actual[key]
			if expectedOK != actualOK {
				return fmt.Sprintf("%s.%s: presence got=%v want=%v (got %#v, want %#v)", path, key, actualOK, expectedOK, actualValue, expectedValue)
			}
			if expectedOK {
				if diff := nativeSRTestDiff(path+"."+key, expectedValue, actualValue); diff != "" {
					return diff
				}
			}
		}
		return ""
	case []any:
		actual, ok := got.([]any)
		if !ok {
			return fmt.Sprintf("%s: got %T, want array", path, got)
		}
		if len(actual) != len(expected) {
			return fmt.Sprintf("%s: length got=%d want=%d", path, len(actual), len(expected))
		}
		for index := range expected {
			if diff := nativeSRTestDiff(path+"["+strconv.Itoa(index)+"]", expected[index], actual[index]); diff != "" {
				return diff
			}
		}
		return ""
	default:
		if !reflect.DeepEqual(want, got) {
			return fmt.Sprintf("%s: got %#v, want %#v", path, got, want)
		}
		return ""
	}
}

func writeNativeSRTestResources(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	resources := map[string]string{
		"meta-sr/character/data.json":           `{"9001":{"id":9001,"name":"测试","star":5,"elem":"量子","weapon":"记忆","talentId":{},"talentCons":{"3":"q","5":"e","a":3,"e":5,"q":3,"t":5,"me":5,"mt":3}}}`,
		"meta-sr/character/测试/data.json":        `{"id":9001,"name":"测试","abbr":"测试","star":5,"elem":"量子","weapon":"记忆","baseAttr":{"hp":1000,"atk":200,"def":100,"speed":100,"cpct":5,"cdmg":50},"attr":{"6":{"attrs":{"hp":100,"atk":20,"def":10,"speed":100,"cpct":5,"cdmg":50},"grow":{"hp":10,"atk":2,"def":1,"speed":0}}},"tree":{"9001201":{"key":"cpct","value":2.5}},"talent":{},"talentCons":{"3":"q","5":"e","a":3,"e":5,"q":3,"t":5,"me":5,"mt":3}}`,
		"meta-sr/weapon/data.json":              `{}`,
		"meta-sr/artifact/data.json":            `{}`,
		"meta-sr/artifact/meta.json":            `{"mainIdx":{},"starData":{}}`,
		"meta-sr/artifact/artis-mark.js":        `export const usefulAttr = {}`,
		"meta-sr/character/测试/imgs/splash.webp": "",
	}
	for name, content := range resources {
		path := filepath.Join(root, "plugins", "miao-plugin", "resources", filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestNativeSRTestDiffUsesJSONNumberEquality(t *testing.T) {
	left := nativeSRTestNormalizeJSON(t, map[string]any{"n": 1, "items": []string{"a"}})
	right := nativeSRTestNormalizeJSON(t, map[string]any{"n": 1.0, "items": []string{"a"}})
	if diff := nativeSRTestDiff("root", left, right); diff != "" {
		t.Fatal(diff)
	}
	if diff := nativeSRTestDiff("root.n", left["n"], 2.0); !strings.Contains(diff, "root.n") {
		t.Fatalf("diff = %q", diff)
	}
}
