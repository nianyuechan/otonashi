package profile

import "testing"

func TestProfileDetailCardKeyTracksIdentityAndGeneration(t *testing.T) {
	base := Request{Name: "雷电将军", UID: "100000001", Game: "gs", Mode: "profile"}
	baseKey := profileDetailCardKey(base, "1")
	if baseKey != profileDetailCardKey(base, "1") {
		t.Fatal("detail key is not deterministic")
	}
	for name, changed := range map[string]Request{
		"generation": {Name: base.Name, UID: base.UID, Game: base.Game, Mode: base.Mode},
		"name":       {Name: "胡桃", UID: base.UID, Game: base.Game, Mode: base.Mode},
		"mode":       {Name: base.Name, UID: base.UID, Game: base.Game, Mode: "dmg"},
		"game":       {Name: base.Name, UID: base.UID, Game: "sr", Mode: base.Mode},
	} {
		generation := "1"
		if name == "generation" {
			generation = "2"
		}
		if profileDetailCardKey(changed, generation) == baseKey {
			t.Errorf("detail key did not change for %s", name)
		}
	}
}

func TestProfileListCardKeyTracksVisibleState(t *testing.T) {
	base := nativeProfileListView{
		UID: "100000001", ServiceName: "MiniGG-Api", Game: "gs", Updated: 1,
		Characters: []nativeProfileListCharacter{
			{ID: 1001, Name: "甘雨", Face: "/meta-gs/character/甘雨/imgs/face.webp", IsNew: true},
			{ID: 1002, Name: "胡桃", Face: "/meta-gs/character/胡桃/imgs/face.webp"},
		},
		HeroURI: "data:image/webp;base64,AAAA",
	}
	baseKey := profileListCardKey(base, "1")
	if profileListCardKey(base, "2") == baseKey {
		t.Fatal("list key ignored generation")
	}
	isNew := base
	isNew.Characters = append([]nativeProfileListCharacter(nil), base.Characters...)
	isNew.Characters[0].IsNew = false
	if profileListCardKey(isNew, "1") == baseKey {
		t.Fatal("list key ignored isNew state")
	}
	order := base
	order.Characters = []nativeProfileListCharacter{base.Characters[1], base.Characters[0]}
	if profileListCardKey(order, "1") == baseKey {
		t.Fatal("list key ignored character order")
	}
	hero := base
	hero.HeroURI = "data:image/webp;base64,BBBB"
	if profileListCardKey(hero, "1") == baseKey {
		t.Fatal("list key ignored hero image")
	}
}

func TestProfileUIDCardKeyTracksBindingsAndMain(t *testing.T) {
	base := nativeUIDListView{
		Games: []nativeUIDGameView{
			{Key: "gs", Name: "原神", Entries: []nativeUIDEntryView{
				{UID: "100000001", Name: "旅行者", Level: 90, Face: "/gs/face.webp", Current: true},
				{UID: "100000002", Name: "甘雨", Level: 90, Face: "/gs/face2.webp"},
			}},
			{Key: "sr", Name: "星穹铁道", Entries: []nativeUIDEntryView{
				{UID: "200000001", Name: "开拓者", Level: 80, Face: "/sr/face.webp", Current: true},
			}},
		},
		Total: 3, HeroURI: "data:image/webp;base64,AAAA",
	}
	baseKey := profileUIDCardKey(base)
	main := base
	main.Games = append([]nativeUIDGameView(nil), base.Games...)
	main.Games[0].Entries = append([]nativeUIDEntryView(nil), base.Games[0].Entries...)
	main.Games[0].Entries[0].Current = false
	main.Games[0].Entries[1].Current = true
	if profileUIDCardKey(main) == baseKey {
		t.Fatal("uid key ignored main selection")
	}
	added := base
	added.Games = append([]nativeUIDGameView(nil), base.Games...)
	added.Games[0].Entries = append([]nativeUIDEntryView(nil), base.Games[0].Entries...)
	added.Games[0].Entries = append(added.Games[0].Entries, nativeUIDEntryView{UID: "100000003", Name: "钟离", Level: 90, Face: "/gs/face3.webp"})
	if profileUIDCardKey(added) == baseKey {
		t.Fatal("uid key ignored a binding change")
	}
	player := base
	player.Games = append([]nativeUIDGameView(nil), base.Games...)
	player.Games[0].Entries = append([]nativeUIDEntryView(nil), base.Games[0].Entries...)
	player.Games[0].Entries[0].Name = "改名后的旅行者"
	if profileUIDCardKey(player) == baseKey {
		t.Fatal("uid key ignored player summary")
	}
	hero := base
	hero.HeroURI = "data:image/webp;base64,BBBB"
	if profileUIDCardKey(hero) == baseKey {
		t.Fatal("uid key ignored hero image")
	}
}
