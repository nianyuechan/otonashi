package memes

import "testing"

func memeGroupOwners(index *memeIndex) map[string]string {
	owners := make(map[string]string)
	for _, group := range index.Groups() {
		for _, entry := range group.Entries {
			owners[entry.Key] = group.Name
		}
	}
	return owners
}

// TestMemeGroupsCoverEveryEntry proves the business groups cover the corpus
// exactly once without recreating empty or one-tag buckets.
func TestMemeGroupsCoverEveryEntry(t *testing.T) {
	index := loadMemeIndex()
	groups := index.Groups()
	if len(groups) == 0 || len(groups) > 8 {
		t.Fatalf("business group count = %d, want 1..8", len(groups))
	}
	total := 0
	var hasOther bool
	for _, group := range groups {
		if len(group.Entries) == 0 {
			t.Fatalf("group %q is empty", group.Name)
		}
		total += len(group.Entries)
		if group.Name == memeGroupOther {
			hasOther = true
		}
	}
	if total != len(index.entries) {
		t.Fatalf("grouped entries = %d, want %d (full coverage)", total, len(index.entries))
	}
	if !hasOther {
		t.Fatal("the 其他 bucket is missing")
	}
}

func TestMemeGroupsUseReadableCategories(t *testing.T) {
	owners := memeGroupOwners(loadMemeIndex())
	cases := map[string]string{
		"bronya_holdsign": memeGroupAnime,
		"capoo_draw":      memeGroupCharacters,
		"wangjingze":      memeGroupInternet,
		"petpet":          memeGroupInteraction,
		"5000choyen":      memeGroupText,
		"rotate_3d":       memeGroupEffects,
		"back_to_work":    memeGroupDaily,
		"charpic":         memeGroupOther,
	}
	for key, want := range cases {
		if got := owners[key]; got != want {
			t.Errorf("%s group = %q, want %q", key, got, want)
		}
	}
}

func TestMemeGroupKeySetsAreUnique(t *testing.T) {
	seen := make(map[string]string)
	for _, set := range memeGroupKeySets {
		for _, key := range set.keys {
			if previous := seen[key]; previous != "" {
				t.Errorf("%s appears in both %s and %s", key, previous, set.name)
			}
			seen[key] = set.name
		}
	}
}

func TestSummaryCardUsesBusinessGroups(t *testing.T) {
	f := newMemeFixture(t)
	card := f.plugin.listCard("")
	groups := f.plugin.currentIndex().Groups()
	if card.GroupCount != len(groups) {
		t.Fatalf("GroupCount = %d, want %d business groups", card.GroupCount, len(groups))
	}
	for _, want := range []string{memeGroupAnime, memeGroupInteraction, memeGroupOther} {
		found := false
		for _, group := range card.Groups {
			if group.Name == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("summary card missing business group %q", want)
		}
	}
}

func TestFilterEntriesAcceptsBusinessGroupAndRawTag(t *testing.T) {
	f := newMemeFixture(t)
	matches := f.plugin.filterEntries(memeGroupCharacters)
	if len(matches) == 0 {
		t.Fatal("business group filter returned no entries")
	}
	for _, entry := range matches {
		if memeGroupOwners(f.plugin.currentIndex())[entry.Key] != memeGroupCharacters {
			t.Fatalf("%s does not belong to %s", entry.Key, memeGroupCharacters)
		}
	}
	matches = f.plugin.filterEntries("米哈游")
	found := false
	for _, entry := range matches {
		if entry.Key == "bronya_holdsign" {
			found = true
		}
	}
	if !found {
		t.Fatal("raw 米哈游 tag filter no longer finds bronya_holdsign")
	}
}
