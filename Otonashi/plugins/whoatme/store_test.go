package whoatme

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func storedItems(t *testing.T, store sdk.KVStore, key string) []Record {
	t.Helper()
	raw, err := store.Get(context.Background(), key)
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return nil
	}
	if err != nil {
		t.Fatalf("store.Get(%q): %v", key, err)
	}
	var stored queue
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatalf("decode %q: %v", key, err)
	}
	return stored.Items
}

func TestParseAtTarget(t *testing.T) {
	cases := []struct {
		name  string
		value any
		id    int64
		all   bool
	}{
		{"string numeric", "12345", 12345, false},
		{"string trimmed", " 67890 ", 67890, false},
		{"string all", "all", 0, true},
		{"string all upper", "ALL", 0, true},
		{"string all mixed", "All", 0, true},
		{"string zero", "0", 0, false},
		{"string negative", "-5", 0, false},
		{"string junk", "abc", 0, false},
		{"float integral", float64(54321), 54321, false},
		{"float fraction", float64(12.5), 0, false},
		{"float zero", float64(0), 0, false},
		{"float negative", float64(-3), 0, false},
		{"float too large", float64(1e16), 0, false},
		{"int64", int64(777), 777, false},
		{"int", int(888), 888, false},
		{"json number", json.Number("999"), 999, false},
		{"json junk", json.Number("x"), 0, false},
		{"nil", nil, 0, false},
	}
	for _, tc := range cases {
		id, all := parseAtTarget(tc.value)
		if id != tc.id || all != tc.all {
			t.Fatalf("%s: parseAtTarget(%v) = (%d, %v), want (%d, %v)",
				tc.name, tc.value, id, all, tc.id, tc.all)
		}
	}
}

func TestMentionTargets(t *testing.T) {
	segments := []sdk.Segment{
		atSegment(float64(2001)),
		atSegment("2001"), // duplicate target
		atSegment("all"),
		atSegment(float64(2002)),
		atSegment(float64(2003)), // sender self, ignored
		atSegment("ALL"),
		sdk.Text("@2004"), // plain text is not a mention
	}
	targets, atAll := mentionTargets(segments, 2003)
	if !atAll || len(targets) != 2 || targets[0] != 2001 || targets[1] != 2002 {
		t.Fatalf("targets = %v atAll = %v, want [2001 2002] true", targets, atAll)
	}
	if targets, atAll := mentionTargets([]sdk.Segment{atSegment(float64(2003))}, 2003); len(targets) != 0 || atAll {
		t.Fatalf("self-only targets = %v atAll = %v, want empty", targets, atAll)
	}
	if targets, atAll := mentionTargets(nil, 2003); len(targets) != 0 || atAll {
		t.Fatalf("empty message targets = %v atAll = %v", targets, atAll)
	}
}

func TestExtractSnippet(t *testing.T) {
	cases := []struct {
		name    string
		message []sdk.Segment
		want    string
	}{
		{"merges text segments", []sdk.Segment{sdk.Text("你好"), sdk.Text("世界")}, "你好世界"},
		{
			"skips at and reply metadata",
			[]sdk.Segment{sdk.Reply(9), sdk.Text("回复 "), atSegment(float64(2001)), sdk.Text(" 收到")},
			"回复 收到",
		},
		{
			"non-text placeholders",
			[]sdk.Segment{
				sdk.Text("看"),
				kindSegment("image"), kindSegment("record"), kindSegment("video"),
				kindSegment("forward"), kindSegment("face"), kindSegment("mface"),
				kindSegment("json"), kindSegment("shake"),
			},
			"看[图片][语音][视频][转发][表情][表情][卡片][其他]",
		},
		{"collapses whitespace", []sdk.Segment{sdk.Text("第一行\n第二行\t  末尾  ")}, "第一行 第二行 末尾"},
		{"empty message", nil, emptySnippet},
		{"only at", []sdk.Segment{atSegment(float64(2001))}, emptySnippet},
		{"blank text", []sdk.Segment{sdk.Text("   \n ")}, emptySnippet},
	}
	for _, tc := range cases {
		if got := extractSnippet(tc.message); got != tc.want {
			t.Fatalf("%s: extractSnippet = %q, want %q", tc.name, got, tc.want)
		}
	}

	exact := strings.Repeat("字", maxSnippetRunes)
	if got := extractSnippet([]sdk.Segment{sdk.Text(exact)}); got != exact {
		t.Fatalf("exact-limit snippet changed: runes = %d", utf8.RuneCountInString(got))
	}
	long := strings.Repeat("字", maxSnippetRunes+10)
	got := extractSnippet([]sdk.Segment{sdk.Text(long)})
	if utf8.RuneCountInString(got) != maxSnippetRunes {
		t.Fatalf("truncated runes = %d, want %d", utf8.RuneCountInString(got), maxSnippetRunes)
	}
	want := strings.Repeat("字", maxSnippetRunes-1) + "…"
	if got != want {
		t.Fatalf("truncated snippet = %q, want %q", got, want)
	}
}

func TestPruneExpiredBoundary(t *testing.T) {
	now := testBase
	at := func(offset time.Duration, id int64) Record {
		return Record{SenderID: 1, MessageID: id, CreatedAt: now.Add(-offset).Unix()}
	}
	items := []Record{
		at(recordTTL, 1),             // exactly 7 days old → expired
		at(recordTTL-time.Second, 2), // 7 days minus 1s → alive
		at(0, 3),                     // fresh
		at(-time.Hour, 4),            // future clock skew → alive
	}
	live := pruneExpired(items, now)
	if len(live) != 3 || live[0].MessageID != 2 || live[1].MessageID != 3 || live[2].MessageID != 4 {
		t.Fatalf("live = %+v, want messages 2, 3, 4", live)
	}
	if got := pruneExpired(nil, now); got != nil {
		t.Fatalf("pruneExpired(nil) = %+v, want nil", got)
	}
}

// interleaveStore simulates another writer landing between appendRecord's Get
// and CompareAndSwap: the first CAS attempt first stores the competing value,
// so the store-level CAS rejects the stale expected value once.
type interleaveStore struct {
	sdk.KVStore
	once  bool
	other []byte
}

func (s *interleaveStore) CompareAndSwap(ctx context.Context, key string, expected, value []byte, ttl time.Duration) (bool, error) {
	if !s.once && expected == nil {
		s.once = true
		if err := s.KVStore.Set(ctx, key, s.other, ttl); err != nil {
			return false, err
		}
	}
	return s.KVStore.CompareAndSwap(ctx, key, expected, value, ttl)
}

func TestAppendRecordRetriesOnCASConflict(t *testing.T) {
	now := testBase
	base := newTestStore()
	otherRecord := Record{SenderID: 70, SenderName: "并发", MessageID: 1, Snippet: "先写入", CreatedAt: now.Unix() - 5}
	otherRaw, err := encodeQueue([]Record{otherRecord})
	if err != nil {
		t.Fatal(err)
	}
	store := &interleaveStore{KVStore: base, other: otherRaw}
	rec := Record{SenderID: 71, SenderName: "我", MessageID: 2, Snippet: "后写入", CreatedAt: now.Unix()}
	if err := appendRecord(t.Context(), store, personalKey(100, 2001), rec, personalQueueLimit, now); err != nil {
		t.Fatalf("appendRecord: %v", err)
	}
	if !store.once {
		t.Fatal("interleave conflict was never triggered")
	}
	items := storedItems(t, base, personalKey(100, 2001))
	if len(items) != 2 || items[0].MessageID != 1 || items[1].MessageID != 2 {
		t.Fatalf("items = %+v, want both records in order", items)
	}
}

type rejectCASStore struct{ sdk.KVStore }

func (rejectCASStore) CompareAndSwap(context.Context, string, []byte, []byte, time.Duration) (bool, error) {
	return false, nil
}

func TestAppendRecordBoundedRetriesReturnConflict(t *testing.T) {
	store := rejectCASStore{KVStore: newTestStore()}
	err := appendRecord(t.Context(), store, personalKey(100, 2001),
		Record{SenderID: 1, CreatedAt: testBase.Unix()}, personalQueueLimit, testBase)
	if err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("appendRecord error = %v, want conflict error", err)
	}
	if items := storedItems(t, store.KVStore, personalKey(100, 2001)); items != nil {
		t.Fatalf("rejected store wrote %+v", items)
	}
}

func TestCaptureReplacesCorruptQueue(t *testing.T) {
	clock := fixedClock(testBase)
	_, recorder := newTestPlugin(t, clock)
	store := newTestStore()
	if err := store.Set(t.Context(), personalKey(100, 2001), []byte("{not-json"), recordTTL); err != nil {
		t.Fatal(err)
	}
	captureEvent(t, recorder, mentionEvent(100, 70, 8, "甲",
		atSegment(float64(2001)), sdk.Text("救回来")), store, nil)
	items := storedItems(t, store, personalKey(100, 2001))
	if len(items) != 1 || items[0].MessageID != 8 || items[0].Snippet != "救回来" {
		t.Fatalf("items = %+v, want a fresh valid record", items)
	}
}
