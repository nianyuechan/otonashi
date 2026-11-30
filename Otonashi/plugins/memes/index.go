package memes

// index.go owns the 土块 (earth-k-plugin) meme corpus and its lookup structure.
// The legacy JS plugin joined all 1090 keywords into one unescaped regular
// expression and ran it against every incoming message. This port keeps the
// exact same corpus but replaces the regexp with a rune trie: unrelated chat is
// rejected on its first rune, hits cost O(keyword length), and keywords are
// always literal, so metacharacters such as "七夕和谁过?" can never act as
// quantifiers. Two behaviours are deliberate improvements over the JS original:
// the longest keyword wins when keywords prefix each other, and matching never
// depends on JSON alternation order.

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// memeCorpus is the verbatim earth-k-plugin bq.json (SHA-256 2580B31C…C434B574).
// It is an index of remote meme-generator templates, not image bytes, so the
// default build stays small and no offline material is implied.
//
//go:embed assets/bq.json
var memeCorpus []byte

// memeExpectedUniqueKeys is the number of distinct template keys in bq.json.
const memeExpectedUniqueKeys = 768

// memeEntry is one remote meme template.
type memeEntry struct {
	Key          string
	MinImages    int
	MaxImages    int
	MinTexts     int
	MaxTexts     int
	DefaultTexts []string
	Keywords     []string
	Tags         []string
}

// MemeTag is one tag bucket exposed to the local list command.
type MemeTag struct {
	Name  string
	Count int
}

// memeTrieNode is a rune-indexed prefix node. A non-nil entry marks a complete
// keyword; keyword keeps the original spelling for parameter parsing.
type memeTrieNode struct {
	children map[rune]*memeTrieNode
	entry    *memeEntry
	keyword  string
}

// memeIndex is immutable after construction, so the accept hook can read it
// concurrently without locks.
type memeIndex struct {
	entries      map[string]*memeEntry
	root         *memeTrieNode
	keywordCount int
	tags         []MemeTag
}

// memeEntryJSON mirrors the wire shape; args_type is intentionally not decoded
// because argument handling is keyed on the template key, exactly like the JS
// handleArgs switch, and skipping it keeps startup parsing cheap.
type memeEntryJSON struct {
	Key    string `json:"key"`
	Params struct {
		MinImages    int      `json:"min_images"`
		MaxImages    int      `json:"max_images"`
		MinTexts     int      `json:"min_texts"`
		MaxTexts     int      `json:"max_texts"`
		DefaultTexts []string `json:"default_texts"`
	} `json:"params_type"`
	Keywords []string `json:"keywords"`
	Tags     []string `json:"tags"`
}

// decodeMemeEntries reads the JSON object in file order. Order matters: when
// two templates claim the same keyword the later one wins, reproducing the
// legacy `bq[keyword] = entry` overwrite.
func decodeMemeEntries(data []byte) ([]*memeEntry, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	token, err := decoder.Token()
	if err != nil {
		return nil, fmt.Errorf("memes: decode corpus: %w", err)
	}
	if delim, ok := token.(json.Delim); !ok || delim != '{' {
		return nil, fmt.Errorf("memes: corpus is not a JSON object")
	}
	var entries []*memeEntry
	for decoder.More() {
		if _, err := decoder.Token(); err != nil {
			return nil, fmt.Errorf("memes: read corpus key: %w", err)
		}
		var raw memeEntryJSON
		if err := decoder.Decode(&raw); err != nil {
			return nil, fmt.Errorf("memes: decode corpus entry: %w", err)
		}
		if strings.TrimSpace(raw.Key) == "" {
			return nil, fmt.Errorf("memes: corpus entry with empty key")
		}
		if len(raw.Keywords) == 0 {
			return nil, fmt.Errorf("memes: corpus entry %q has no keywords", raw.Key)
		}
		entries = append(entries, &memeEntry{
			Key:          raw.Key,
			MinImages:    raw.Params.MinImages,
			MaxImages:    raw.Params.MaxImages,
			MinTexts:     raw.Params.MinTexts,
			MaxTexts:     raw.Params.MaxTexts,
			DefaultTexts: raw.Params.DefaultTexts,
			Keywords:     raw.Keywords,
			Tags:         raw.Tags,
		})
	}
	return entries, nil
}

// newMemeIndex builds the trie and keyword map from ordered entries.
func newMemeIndex(ordered []*memeEntry) *memeIndex {
	index := &memeIndex{
		entries: make(map[string]*memeEntry, len(ordered)),
		root:    &memeTrieNode{children: make(map[rune]*memeTrieNode)},
	}
	for _, entry := range ordered {
		index.entries[entry.Key] = entry
		index.keywordCount += len(entry.Keywords)
		for _, keyword := range entry.Keywords {
			index.insert(keyword, entry)
		}
	}
	tagCounts := make(map[string]int)
	for _, entry := range index.entries {
		for _, tag := range entry.Tags {
			tagCounts[tag]++
		}
	}
	index.tags = make([]MemeTag, 0, len(tagCounts))
	for name, count := range tagCounts {
		index.tags = append(index.tags, MemeTag{Name: name, Count: count})
	}
	sort.Slice(index.tags, func(i, j int) bool {
		if index.tags[i].Count != index.tags[j].Count {
			return index.tags[i].Count > index.tags[j].Count
		}
		return index.tags[i].Name < index.tags[j].Name
	})
	return index
}

func (ix *memeIndex) insert(keyword string, entry *memeEntry) {
	node := ix.root
	for _, r := range keyword {
		child, ok := node.children[r]
		if !ok {
			child = &memeTrieNode{children: make(map[rune]*memeTrieNode)}
			node.children[r] = child
		}
		node = child
	}
	// Duplicate keywords resolve to the later entry, matching the JS map write.
	node.entry = entry
	node.keyword = keyword
}

// Match returns the template whose keyword is the longest literal prefix of
// text. A nil entry means the message is ordinary chat. The walk never
// allocates and stops at the first rune outside the trie.
func (ix *memeIndex) Match(text string) (*memeEntry, string) {
	if ix == nil || text == "" {
		return nil, ""
	}
	node := ix.root
	var entry *memeEntry
	var keyword string
	for _, r := range text {
		child, ok := node.children[r]
		if !ok {
			break
		}
		node = child
		if node.entry != nil {
			entry = node.entry
			keyword = node.keyword
		}
	}
	return entry, keyword
}

// TagSummary returns tag buckets sorted by descending entry count.
func (ix *memeIndex) TagSummary() []MemeTag {
	if ix == nil {
		return nil
	}
	return append([]MemeTag(nil), ix.tags...)
}

// lookupKeyword resolves a literal keyword for the list command.
func (ix *memeIndex) lookupKeyword(keyword string) *memeEntry {
	node := ix.root
	for _, r := range keyword {
		child, ok := node.children[r]
		if !ok {
			return nil
		}
		node = child
	}
	return node.entry
}

// filter rebuilds the index with only the templates the live generator can
// render. Keywords of missing templates disappear from matching entirely, and
// all counts/tag buckets follow the reduced set instead of the full corpus.
func (ix *memeIndex) filter(available map[string]bool) *memeIndex {
	entries := make([]*memeEntry, 0, len(available))
	for key, entry := range ix.entries {
		if available[key] {
			entries = append(entries, entry)
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Key < entries[j].Key })
	return newMemeIndex(entries)
}

func loadMemeIndex() *memeIndex {
	entries, err := decodeMemeEntries(memeCorpus)
	if err != nil {
		panic(err.Error())
	}
	return newMemeIndex(entries)
}
