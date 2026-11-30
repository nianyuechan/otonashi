package memes

import (
	"encoding/json"
	"testing"
)

// decodeArgs is a test helper that unmarshals the args JSON sent to the remote
// meme-generator API.
func decodeArgs(t *testing.T, raw string) map[string]any {
	t.Helper()
	var args map[string]any
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		t.Fatalf("args %q is not JSON: %v", raw, err)
	}
	return args
}

// TestBuildMemeArgsSpecialCases ports the JS handleArgs switch one case at a
// time so no template loses its extra parameter handling in the Go rewrite.
func TestBuildMemeArgsSpecialCases(t *testing.T) {
	cases := []struct {
		key      string
		arg      string
		userName string
		field    string
		want     any
	}{
		{"look_flat", "", "", "ratio", float64(2)},
		{"look_flat", "5", "", "ratio", float64(5)},
		{"crawl", "7", "", "number", float64(7)},
		{"symmetric", "右", "", "direction", "right"},
		{"symmetric", "上", "", "direction", "top"},
		{"symmetric", "不存在", "", "direction", "left"},
		{"petpet", "圆", "", "circle", true},
		{"petpet", "", "", "circle", false},
		{"jiji_king", "圆", "", "circle", true},
		{"kirby_hammer", "", "", "circle", false},
		{"my_friend", "", "@小明", "name", "小明"},
		{"my_friend", "自定义", "@小明", "name", "自定义"},
		{"looklook", "翻转", "", "mirror", true},
		{"looklook", "", "", "mirror", false},
		{"always", "", "", "mode", "normal"},
		{"always", "循环", "", "mode", "loop"},
		{"always", "套娃", "", "mode", "circle"},
		{"gun", "左", "", "position", "left"},
		{"gun", "两边", "", "position", "both"},
		{"bubble_tea", "", "", "position", "right"},
	}
	for _, tc := range cases {
		raw := buildMemeArgs(tc.key, tc.arg, tc.userName)
		args := decodeArgs(t, raw)
		if got := args[tc.field]; got != tc.want {
			t.Errorf("buildMemeArgs(%q, %q, %q)[%q] = %v, want %v", tc.key, tc.arg, tc.userName, tc.field, got, tc.want)
		}
		infos, ok := args["user_infos"].([]any)
		if !ok || len(infos) != 1 {
			t.Fatalf("buildMemeArgs(%q) user_infos = %v, want one entry", tc.key, args["user_infos"])
		}
		info := infos[0].(map[string]any)
		if info["gender"] != "unknown" {
			t.Errorf("user_infos gender = %v, want unknown", info["gender"])
		}
	}
}

// TestBuildMemeArgsCrawlDefault keeps the legacy random page number within the
// documented 1..92 range when the user gives no explicit number.
func TestBuildMemeArgsCrawlDefault(t *testing.T) {
	for i := 0; i < 32; i++ {
		args := decodeArgs(t, buildMemeArgs("crawl", "", ""))
		number, ok := args["number"].(float64)
		if !ok || number < 1 || number > 92 {
			t.Fatalf("crawl default number = %v, want 1..92", args["number"])
		}
	}
}

// TestBuildMemeArgsOrdinaryTemplate proves that templates without special
// handling still carry the user info block and nothing unexpected.
func TestBuildMemeArgsOrdinaryTemplate(t *testing.T) {
	args := decodeArgs(t, buildMemeArgs("play_baseball", "", "张三"))
	infos := args["user_infos"].([]any)
	info := infos[0].(map[string]any)
	if info["name"] != "张三" {
		t.Fatalf("user_infos name = %v, want 张三", info["name"])
	}
	if _, exists := args["ratio"]; exists {
		t.Fatal("ordinary template gained an unexpected ratio argument")
	}
}
