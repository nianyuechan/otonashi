package logier

import (
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestCPMakerDescriptorDeclaresStorageAndRender(t *testing.T) {
	plugin := NewCPMaker(CPMakerOptions{})
	descriptor := plugin.Descriptor()
	if descriptor.ID != CPMakerPluginID || descriptor.Version != CPMakerVersion || descriptor.Priority != CPMakerPriority {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	if len(descriptor.Events) != 1 || descriptor.Events[0] != "message" {
		t.Fatalf("events = %v", descriptor.Events)
	}
	want := map[sdk.Capability]bool{
		sdk.CapabilityMessages: true,
		sdk.CapabilityStorage:  true,
		sdk.CapabilityRender:   true,
	}
	if len(descriptor.Capabilities) != len(want) {
		t.Fatalf("capabilities = %v", descriptor.Capabilities)
	}
	for _, capability := range descriptor.Capabilities {
		if !want[capability] {
			t.Fatalf("unexpected capability %q", capability)
		}
		delete(want, capability)
	}
	if len(want) != 0 {
		t.Fatalf("missing capabilities: %v", want)
	}
}

func TestCPSanitizeNameMatchesOriginalWhitelist(t *testing.T) {
	for _, test := range []struct {
		name string
		raw  string
		want string
	}{
		{name: "plain chinese", raw: "小满", want: "小满"},
		{name: "emoji removed", raw: "😀小满🌙", want: "小满"},
		{name: "ascii and underscore kept", raw: "abc_123", want: "abc_12"},
		{name: "cjk punctuation kept", raw: "「小满」", want: "「小满」"},
		{name: "fullwidth kept", raw: "ＡＢ", want: "ＡＢ"},
		{name: "long name truncated to six runes", raw: "一二三四五六七八九十", want: "一二三四五六"},
		{name: "empty fallback", raw: "", want: cpFallbackName},
		{name: "emoji-only fallback", raw: "😀😀", want: cpFallbackName},
		{name: "whitespace-only fallback", raw: "   ", want: cpFallbackName},
		{name: "kana removed", raw: "こんにちは", want: cpFallbackName},
	} {
		if got := cpSanitizeName(test.raw); got != test.want {
			t.Fatalf("%s: cpSanitizeName(%q) = %q, want %q", test.name, test.raw, got, test.want)
		}
	}
}

func TestCPMemberNamePrefersCardAndFallsBack(t *testing.T) {
	for _, test := range []struct {
		name   string
		member sdk.GroupMemberInfo
		want   string
	}{
		{name: "card wins", member: sdk.GroupMemberInfo{Card: "群名片", Nickname: "昵称"}, want: "群名片"},
		{name: "nickname fallback", member: sdk.GroupMemberInfo{Nickname: "昵称"}, want: "昵称"},
		{name: "blank card uses nickname", member: sdk.GroupMemberInfo{Card: "  ", Nickname: "昵称"}, want: "昵称"},
		{name: "both empty", member: sdk.GroupMemberInfo{}, want: cpFallbackName},
		{name: "emoji-only card uses fallback", member: sdk.GroupMemberInfo{Card: "😀"}, want: cpFallbackName},
	} {
		if got := cpMemberName(test.member); got != test.want {
			t.Fatalf("%s: cpMemberName = %q, want %q", test.name, got, test.want)
		}
	}
}

func TestCPRecordValidationRejectsStaleOrPartialData(t *testing.T) {
	valid := cpRecord{Version: cpRecordVer, Date: "2026-11-16", PartnerID: 10001, PartnerName: "小满"}
	if !validCPRecord(valid) {
		t.Fatalf("valid record rejected")
	}
	for _, record := range []cpRecord{
		{Version: 0, Date: "2026-11-16", PartnerID: 10001, PartnerName: "小满"},
		{Version: cpRecordVer, Date: "", PartnerID: 10001, PartnerName: "小满"},
		{Version: cpRecordVer, Date: "2026-11-16", PartnerID: 0, PartnerName: "小满"},
		{Version: cpRecordVer, Date: "2026-11-16", PartnerID: 10001, PartnerName: "  "},
	} {
		if validCPRecord(record) {
			t.Fatalf("invalid record accepted: %+v", record)
		}
	}
}

// A same-day record whose display name is abnormal stays reusable (the pair is
// identified by partner id), but the displayed snapshot must never exceed the
// six-rune draw bound.
func TestCPStoredNameNormalizesEveryAbnormalShape(t *testing.T) {
	for _, raw := range []string{
		strings.Repeat("长", 1024),
		strings.Repeat("长", 7),
		"一二三四五六七八",
		"😀😀",
		"こんにちは",
	} {
		name := cpStoredName(raw)
		if got := len([]rune(name)); got > cpNameRuneLimit {
			t.Fatalf("cpStoredName(%q) = %q (%d runes)", raw, name, got)
		}
	}
	if got := cpStoredName(strings.Repeat("长", 1024)); got != strings.Repeat("长", cpNameRuneLimit) {
		t.Fatalf("1024-rune name normalized to %q", got)
	}
	if got := cpStoredName("😀😀"); got != cpFallbackName {
		t.Fatalf("emoji-only stored name = %q, want fallback", got)
	}

	record := cpRecord{Version: cpRecordVer, Date: "2026-11-16", PartnerID: 10001, PartnerName: strings.Repeat("长", 1024)}
	if !validCPRecord(record) {
		t.Fatalf("a same-day record with a long display name must stay reusable")
	}
	data := cpCardDataOf(&sdk.Event{UserID: 20}, record.Date, record, true)
	if got := len([]rune(data.Partner)); got != cpNameRuneLimit {
		t.Fatalf("card partner runes = %d, want %d", got, cpNameRuneLimit)
	}
	if data.PartnerID != "10001" || data.Date != record.Date || data.Status != cpReuseStatus {
		t.Fatalf("normalized card data = %+v", data)
	}
	if text := cpText(data, ""); !strings.Contains(text, strings.Repeat("长", cpNameRuneLimit)) ||
		strings.Contains(text, strings.Repeat("长", cpNameRuneLimit+1)) {
		t.Fatalf("text fallback escaped the display bound: %q", text)
	}
}

func TestCPPickCandidateFiltersGroupAndNormalizesRandom(t *testing.T) {
	members := []sdk.GroupMemberInfo{
		{GroupID: 100, UserID: 12, Nickname: "后"},
		{GroupID: 200, UserID: 11, Nickname: "外群"},
		{GroupID: 100, UserID: 10, Nickname: "前"},
		{GroupID: 100, UserID: 10, Nickname: "重复"},
		{GroupID: 100, UserID: 99, Nickname: "机器人"},
		{GroupID: 100, UserID: 0, Nickname: "非法"},
		{GroupID: 100, UserID: 10, Nickname: "机器人"},
		{GroupID: 100, UserID: 20, Nickname: "请求者"},
	}
	cases := []struct {
		name string
		rand int
		want int64
	}{
		{name: "first", rand: 0, want: 10},
		{name: "last", rand: 1, want: 12},
		{name: "negative wraps", rand: -1, want: 12},
		{name: "overflow-ish wraps", rand: 1 << 30, want: 10},
	}
	for _, test := range cases {
		plugin := &cpMakerPlugin{random: func(int) int { return test.rand }}
		candidate, ok := plugin.pickCandidate(members, 100, 99, 20)
		if !ok || candidate.ID != test.want {
			t.Fatalf("%s: candidate = %+v ok=%v, want id %d", test.name, candidate, ok, test.want)
		}
	}
}

func TestCPTextCarriesEveryCardField(t *testing.T) {
	data := cpCardData{
		Requester: "请求者名片",
		Partner:   "小满",
		PartnerID: "10001",
		Date:      "2026-11-16",
		Status:    cpFirstStatus,
	}
	text := cpText(data, "渲染暂不可用")
	for _, want := range []string{"【今日CP】请求者名片", "对象：小满", "身份：QQ 10001", "日期：2026-11-16", "状态：今日新配对", "（渲染暂不可用）"} {
		if !strings.Contains(text, want) {
			t.Fatalf("cpText missing %q: %s", want, text)
		}
	}
}
