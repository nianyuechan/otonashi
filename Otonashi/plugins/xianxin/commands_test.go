package xianxin

import (
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestParseCommand(t *testing.T) {
	tests := []struct {
		text      string
		wantOK    bool
		wantKind  string
		wantVar   string
		wantKey   string
		wantIndex int
		wantHas   bool
		wantValid bool
	}{
		{text: "#cos", wantOK: true, wantKind: commandCosList, wantVar: "ys"},
		{text: "cos", wantOK: true, wantKind: commandCosList, wantVar: "ys"},
		{text: "#cos 3", wantOK: true, wantKind: commandCosList, wantVar: "ys", wantIndex: 3, wantHas: true, wantValid: true},
		{text: "cosdby", wantOK: true, wantKind: commandCosList, wantVar: "dby"},
		{text: "#cosdby 12", wantOK: true, wantKind: commandCosList, wantVar: "dby", wantIndex: 12, wantHas: true, wantValid: true},
		{text: "#cos 刻晴", wantOK: true, wantKind: commandCosSearch, wantVar: "ys", wantKey: "刻晴"},
		{text: "cosdby 芙宁娜", wantOK: true, wantKind: commandCosSearch, wantVar: "dby", wantKey: "芙宁娜"},
		{text: "#cos详情", wantOK: true, wantKind: commandCosDetail, wantVar: "ys"},
		{text: "#cosdby12详情", wantOK: true, wantKind: commandCosDetail, wantVar: "dby", wantIndex: 12, wantHas: true, wantValid: true},
		{text: "#cos 3 详情", wantOK: true, wantKind: commandCosDetail, wantVar: "ys", wantIndex: 3, wantHas: true, wantValid: true},
		{text: "#同人", wantOK: true, wantKind: commandAcgnList, wantVar: "acgn"},
		{text: "同人2", wantOK: true, wantKind: commandAcgnList, wantVar: "acgn", wantIndex: 2, wantHas: true, wantValid: true},
		{text: "#同人 芙宁娜", wantOK: true, wantKind: commandAcgnSearch, wantVar: "acgn", wantKey: "芙宁娜"},
		{text: "#同人详情", wantOK: true, wantKind: commandAcgnDetail, wantVar: "acgn"},
		{text: "#同人2详情", wantOK: true, wantKind: commandAcgnDetail, wantVar: "acgn", wantIndex: 2, wantHas: true, wantValid: true},
		{text: "#热门话题", wantOK: true, wantKind: commandHot},
		{text: "热门话题 2", wantOK: true, wantKind: commandHot, wantIndex: 2, wantHas: true, wantValid: true},
		{text: "#wiki 雷电将军", wantOK: true, wantKind: commandWiki, wantKey: "雷电将军"},
		{text: "wiki", wantOK: true, wantKind: commandWiki},
		{text: "#攻略 深渊 12 层", wantOK: true, wantKind: commandStrategy, wantKey: "深渊 12 层"},
		{text: "攻略", wantOK: true, wantKind: commandStrategy},
		{text: "#大地图", wantOK: true, wantKind: commandMap},
		{text: "大地图 神瞳", wantOK: true, wantKind: commandMap, wantKey: "神瞳"},
		{text: "#大地图 宝箱 位置", wantOK: true, wantKind: commandMap, wantKey: "宝箱 位置"},
		{text: "#大地图x", wantOK: false},
		{text: "#cos999999999999999999999999", wantOK: true, wantKind: commandCosList, wantVar: "ys", wantHas: true, wantValid: false},
		{text: "#cosx", wantOK: false},
		{text: "hello", wantOK: false},
		{text: "#攻略x", wantOK: false},
		{text: "", wantOK: false},
	}
	for _, test := range tests {
		got, ok := parseCommand(test.text)
		if ok != test.wantOK {
			t.Fatalf("parseCommand(%q) ok = %v, want %v", test.text, ok, test.wantOK)
		}
		if !ok {
			continue
		}
		if got.kind != test.wantKind || got.variant != test.wantVar || got.keyword != test.wantKey ||
			got.index != test.wantIndex || got.hasIndex != test.wantHas || got.validIndex != test.wantValid {
			t.Fatalf("parseCommand(%q) = %+v", test.text, got)
		}
	}
}

func TestRulePatternsMatchParsedCommands(t *testing.T) {
	rules := []struct {
		pattern string
		texts   []string
	}{
		{cosDetailPattern, []string{"#cos详情", "#cosdby12详情", "cos 3 详情"}},
		{acgnDetailPattern, []string{"#同人详情", "#同人2详情"}},
		{cosListPattern, []string{"#cos", "#cos 3", "#cosdby", "#cosdby 12"}},
		{cosSearchPattern, []string{"#cos 刻晴", "#cosdby 芙宁娜"}},
		{acgnListPattern, []string{"#同人", "同人2"}},
		{acgnSearchPattern, []string{"#同人 芙宁娜"}},
		{hotPattern, []string{"#热门话题", "热门话题 2"}},
		{wikiPattern, []string{"#wiki 雷电将军", "wiki"}},
		{strategyPattern, []string{"#攻略 深渊", "攻略"}},
		{mapPattern, []string{"#大地图", "#大地图 神瞳", "大地图 宝箱"}},
	}
	compiled := map[string]bool{}
	for _, rule := range rules {
		if !compiled[rule.pattern] {
			if _, ok := parseCommand(rule.texts[0]); !ok {
				t.Fatalf("sample %q did not parse", rule.texts[0])
			}
			compiled[rule.pattern] = true
		}
		for _, text := range rule.texts {
			if _, ok := parseCommand(text); !ok {
				t.Fatalf("sample %q did not parse", text)
			}
		}
	}
	var _ = sdk.Descriptor{}
}
