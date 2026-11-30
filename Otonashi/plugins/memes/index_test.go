package memes

import (
	"fmt"
	"testing"
)

// TestLoadMemeIndexCounts pins the full 土块 corpus copied from
// earth-k-plugin/resources/bq.json: 768 raw JSON entries and 1090 keywords.
// The Go port must not silently drop entries when it replaces the legacy
// 1090-branch regular expression with a trie.
func TestLoadMemeIndexCounts(t *testing.T) {
	index := loadMemeIndex()
	if got, want := len(index.entries), memeExpectedUniqueKeys; got != want {
		t.Fatalf("unique entry keys = %d, want %d", got, want)
	}
	if got, want := index.keywordCount, 1090; got != want {
		t.Fatalf("keyword count = %d, want %d", got, want)
	}
}

// TestMemeIndexMatchRealKeywords checks representative real keywords across
// scripts: Chinese, mixed-case ASCII and keywords carrying regexp metacharacters.
// The legacy JS built one unescaped regexp, so "七夕和谁过?" treated "?" as a
// quantifier; the trie matches it literally and is immune by construction.
func TestMemeIndexMatchRealKeywords(t *testing.T) {
	index := loadMemeIndex()
	cases := []struct {
		text    string
		key     string
		keyword string
	}{
		// "打棒球" is claimed by both a_jj_play_baseball and the later
		// play_baseball; the later entry wins, exactly like the JS map write.
		{"打棒球", "play_baseball", "打棒球"},
		{"打棒球 一起", "play_baseball", "打棒球"},
		{"baby", "baby", "baby"},
		{"Baby", "baby", "Baby"},
		{"BB", "baby", "BB"},
		{"七夕和谁过?", "qixi_festival", "七夕和谁过?"},
		{"七夕和谁过", "qixi_festival", "七夕和谁过"},
	}
	for _, tc := range cases {
		entry, keyword := index.Match(tc.text)
		if entry == nil {
			t.Fatalf("Match(%q) found nothing, want %q", tc.text, tc.key)
		}
		if entry.Key != tc.key || keyword != tc.keyword {
			t.Fatalf("Match(%q) = (%q, %q), want (%q, %q)", tc.text, entry.Key, keyword, tc.key, tc.keyword)
		}
	}
}

// TestMemeIndexMatchRejectsUnrelatedText proves the accept hook can answer in
// O(prefix) without scanning every keyword: unrelated prose must miss.
func TestMemeIndexMatchRejectsUnrelatedText(t *testing.T) {
	index := loadMemeIndex()
	for _, text := range []string{"", "今天天气怎么样", "#签到", "zzzzzz", "打"} {
		if entry, keyword := index.Match(text); entry != nil {
			t.Fatalf("Match(%q) unexpectedly hit (%q, %q)", text, entry.Key, keyword)
		}
	}
}

// TestMemeIndexDuplicateKeywordKeepsLastEntry mirrors the legacy JS map write
// (`bq[keyword] = entry`), where the later JSON entry wins. "跳舞" belongs to
// both stickman_dancing and tiaowu_mao; tiaowu_mao appears later in bq.json.
func TestMemeIndexDuplicateKeywordKeepsLastEntry(t *testing.T) {
	index := loadMemeIndex()
	entry, keyword := index.Match("跳舞")
	if entry == nil {
		t.Fatal("Match(跳舞) found nothing")
	}
	if keyword != "跳舞" {
		t.Fatalf("matched keyword = %q, want 跳舞", keyword)
	}
	if entry.Key != "tiaowu_mao" {
		t.Fatalf("duplicate keyword resolved to %q, want tiaowu_mao (last entry wins)", entry.Key)
	}
}

// TestMemeIndexLongestKeywordWins pins the one deliberate behaviour change from
// the JS alternation: when one keyword is a prefix of another, the longest
// literal wins instead of whichever alternative the regexp engine happened to
// try first. That removes order-dependent surprises for users.
func TestMemeIndexLongestKeywordWins(t *testing.T) {
	short := &memeEntry{Key: "short", Keywords: []string{"打"}}
	long := &memeEntry{Key: "long", Keywords: []string{"打棒球"}}
	index := newMemeIndex([]*memeEntry{short, long})
	entry, keyword := index.Match("打棒球 出发")
	if entry == nil || entry.Key != "long" || keyword != "打棒球" {
		t.Fatalf("longest match = (%v, %q), want long/打棒球", entry, keyword)
	}
	entry, keyword = index.Match("打游戏")
	if entry == nil || entry.Key != "short" || keyword != "打" {
		t.Fatalf("prefix match = (%v, %q), want short/打", entry, keyword)
	}
}

// TestMemeIndexParamsType checks that the generation constraints survive the
// port: min_images/min_texts drive form assembly, so losing them breaks every
// remote call. Counts are taken from the JSON corpus itself.
func TestMemeIndexParamsType(t *testing.T) {
	index := loadMemeIndex()
	entry := index.entries["5000choyen"]
	if entry == nil {
		t.Fatal("5000choyen missing")
	}
	if entry.MinImages != 0 || entry.MinTexts != 2 {
		t.Fatalf("5000choyen params = (%d images, %d texts), want (0, 2)", entry.MinImages, entry.MinTexts)
	}
	if len(entry.DefaultTexts) != 2 {
		t.Fatalf("5000choyen default texts = %v, want two entries", entry.DefaultTexts)
	}
	var zeroImage, oneImage, twoImage int
	for _, item := range index.entries {
		switch item.MinImages {
		case 0:
			zeroImage++
		case 1:
			oneImage++
		case 2:
			twoImage++
		}
	}
	// bq.json has duplicate object keys; assert against the deduplicated map by
	// checking the three buckets sum to the unique key count.
	if zeroImage+oneImage+twoImage != len(index.entries) {
		t.Fatalf("image buckets (%d+%d+%d) do not cover %d entries", zeroImage, oneImage, twoImage, len(index.entries))
	}
}

// TestMemeIndexTagSummary feeds the local list command: tags are metadata only,
// never part of matching, but they must remain available for grouping.
func TestMemeIndexTagSummary(t *testing.T) {
	index := loadMemeIndex()
	tags := index.TagSummary()
	if len(tags) == 0 {
		t.Fatal("no tags loaded")
	}
	var mihoyo int
	for _, tag := range tags {
		if tag.Name == "米哈游" {
			mihoyo = tag.Count
		}
	}
	if mihoyo == 0 {
		t.Fatal("米哈游 tag missing from summary")
	}
}

// BenchmarkMemeIndexMatchHit measures the hot accept path for a real keyword.
func BenchmarkMemeIndexMatchHit(b *testing.B) {
	index := loadMemeIndex()
	texts := []string{"打棒球", "doro点赞", "七夕和谁过?", "5000兆 我去 洛天依"}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		index.Match(texts[i%len(texts)])
	}
}

// BenchmarkMemeIndexMatchMiss measures the common case: ordinary chat that must
// be rejected almost immediately so dispatch latency never grows with 1090 words.
func BenchmarkMemeIndexMatchMiss(b *testing.B) {
	index := loadMemeIndex()
	texts := []string{"今天天气怎么样", "#签到", "hello world", "晚安"}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		index.Match(texts[i%len(texts)])
	}
}

// BenchmarkMemeIndexMatchLongInput guards against pathological scans on long
// messages that start with a keyword prefix but diverge later.
func BenchmarkMemeIndexMatchLongInput(b *testing.B) {
	index := loadMemeIndex()
	text := "打棒球" + fmt.Sprintf("%0*d", 2000, 7)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		index.Match(text)
	}
}
