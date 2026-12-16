package profile

import "testing"

func TestParseProfileCommandMatchesTRSSModes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		text         string
		wantName     string
		wantUID      string
		wantMode     string
		wantDmgIdx   int
		wantInputIdx bool
		wantGame     string
	}{
		{name: "genshin profile", text: "#胡桃面板", wantName: "胡桃", wantMode: "profile"},
		{name: "starrail profile", text: "#遐蝶面板", wantName: "遐蝶", wantMode: "profile"},
		{name: "explicit starrail", text: "#星铁遐蝶面板", wantName: "遐蝶", wantMode: "profile", wantGame: "sr"},
		{name: "starrail asterisk", text: "*瑕蝶面板", wantName: "瑕蝶", wantMode: "profile", wantGame: "sr"},
		{name: "uid", text: "#胡桃面板123456789", wantName: "胡桃", wantUID: "123456789", wantMode: "profile"},
		{name: "legacy panel spelling", text: "胡桃面版", wantName: "胡桃", wantMode: "profile"},
		{name: "refresh prefix", text: "#胡桃更新面板", wantName: "胡桃", wantMode: "refresh"},
		{name: "artifacts", text: "#胡桃圣遗物", wantName: "胡桃", wantMode: "artis"},
		{name: "relics", text: "#遐蝶遗器", wantName: "遐蝶", wantMode: "artis"},
		{name: "damage default", text: "#胡桃伤害", wantName: "胡桃", wantMode: "dmg"},
		{name: "damage index", text: "#胡桃伤害3", wantName: "胡桃", wantMode: "dmg", wantDmgIdx: 3, wantInputIdx: true},
		{name: "weapon keeps damage mode", text: "#胡桃武器2", wantName: "胡桃", wantMode: "dmg", wantDmgIdx: 2, wantInputIdx: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, ok := parseProfileCommand(test.text)
			if !ok {
				t.Fatalf("parseProfileCommand(%q) did not match", test.text)
			}
			if got.Name != test.wantName || got.UID != test.wantUID || got.Mode != test.wantMode || got.DamageIndex != test.wantDmgIdx || got.IndexIsInput != test.wantInputIdx || got.Game != test.wantGame {
				t.Fatalf("parseProfileCommand(%q) = %+v, want name=%q uid=%q mode=%q dmg=%d input=%v game=%q", test.text, got, test.wantName, test.wantUID, test.wantMode, test.wantDmgIdx, test.wantInputIdx, test.wantGame)
			}
		})
	}
}

func TestParseProfileCommandSkipsUnmigratedModes(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"#胡桃圣遗物", "#遐蝶遗器", "#胡桃面板换攻击沙", "#胡桃面板改配装", "#胡桃最高分"} {
		command, ok := parseProfileCommand(text)
		if !ok {
			continue
		}
		if command.Mode == "profile" || command.Mode == "dmg" {
			t.Fatalf("parseProfileCommand(%q) = %+v, want an unmigrated mode", text, command)
		}
	}
}

func TestParseProfileCommandUsesWholeTRSSKeywords(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		text     string
		wantName string
		wantMode string
	}{
		{text: "#胡桃高录入面板", wantName: "胡桃高录入面板", wantMode: "profile"},
		{text: "#胡桃最高录入面板", wantName: "胡桃录入面板", wantMode: "rank-dmg"},
		{text: "#胡桃最高A录入面板", wantName: "胡桃A录入面板", wantMode: "rank-dmg"},
	} {
		got, ok := parseProfileCommand(test.text)
		if !ok {
			t.Fatalf("parseProfileCommand(%q) did not match", test.text)
		}
		if got.Name != test.wantName || got.Mode != test.wantMode {
			t.Fatalf("parseProfileCommand(%q) = %+v, want name=%q mode=%q", test.text, got, test.wantName, test.wantMode)
		}
	}
}

func TestParseProfileListAndRefreshCommands(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		text     string
		refresh  bool
		wantUID  string
		wantGame string
	}{
		{text: "*更新面板", refresh: true, wantGame: "sr"},
		{text: "*面板更新100000002", refresh: true, wantUID: "100000002", wantGame: "sr"},
		{text: "#星铁全部面板更新 100000002", refresh: true, wantUID: "100000002", wantGame: "sr"},
		{text: "#原神更新面板100000001", refresh: true, wantUID: "100000001", wantGame: "gs"},
		{text: "*面板", wantGame: "sr"},
		{text: "#星铁面板列表100000002", wantUID: "100000002", wantGame: "sr"},
		{text: "#角色面板 100000001", wantUID: "100000001", wantGame: "gs"},
	} {
		var got profileListCommand
		var ok bool
		if test.refresh {
			got, ok = parseProfileRefreshCommand(test.text)
		} else {
			got, ok = parseProfileListCommand(test.text)
		}
		if !ok || got.UID != test.wantUID || got.Game != test.wantGame {
			t.Errorf("parse %q = %+v, %v; want uid=%q game=%q", test.text, got, ok, test.wantUID, test.wantGame)
		}
	}
}

func TestParseProfileCommandRejectsNonProfileText(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"", "胡桃", "#更新面板", "#胡桃面板更新", "#面板列表", "#喵喵帮助"} {
		if got, ok := parseProfileCommand(text); ok {
			t.Errorf("parseProfileCommand(%q) unexpectedly matched %+v", text, got)
		}
	}
}
