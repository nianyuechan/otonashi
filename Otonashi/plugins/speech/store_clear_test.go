package speech

// store_clear_test.go pins the clear-group failure semantics: only a missing
// member index is treated as "nothing to enumerate"; a real storage failure or
// a corrupt index aborts before any key is deleted so confirmClear reports the
// failure and the data stays intact.

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// groupGetFaultStore fails only the Get for one key; every other operation
// delegates to the real in-memory store.
type groupGetFaultStore struct {
	*memStore
	failKey string
	getErr  error
}

func (s *groupGetFaultStore) Get(ctx context.Context, key string) ([]byte, error) {
	if key == s.failKey && s.getErr != nil {
		return nil, s.getErr
	}
	return s.memStore.Get(ctx, key)
}

// snapshotValues copies every stored key and its bytes for an untouched check.
func snapshotValues(store *memStore) map[string]string {
	store.mu.Lock()
	defer store.mu.Unlock()
	out := make(map[string]string, len(store.values))
	for key, value := range store.values {
		out[key] = string(value)
	}
	return out
}

// seedClearableGroup writes every key clearGroup touches: one member record,
// its achievement profile, the group index, the account index and group meta.
func seedClearableGroup(t *testing.T, store *memStore) {
	t.Helper()
	seedGroupRaw(t, store, 10001, 20002, []UserStats{{UserID: 30003, Nickname: "甲", Total: 3}})
	store.seed(t, achievementKey(10001, 20002, 30003), AchievementProfile{Unlocked: map[string]UnlockedAch{"speech.first_word": {UnlockedAt: 1}}})
	store.seed(t, groupMetaKey(10001, 20002), groupMetaRecord{Name: "测试群", At: testNow.Unix()})
}

func TestClearGroupAbortsOnIndexReadError(t *testing.T) {
	store := newMemStore()
	seedClearableGroup(t, store)
	before := snapshotValues(store)

	faulty := &groupGetFaultStore{memStore: store, failKey: groupKey(10001, 20002), getErr: errors.New("storage unavailable")}
	plugin := newTestPlugin(t, Options{})
	ctx := masterContext(&fakeSender{}, faulty, "#确认清除统计")
	// Pre-populate every cache mirror so we can prove the failed clear drops none.
	plugin.store.cache.markGroup(10001, 20002)
	plugin.store.cache.markMembers(groupKey(10001, 20002), []int64{30003})
	plugin.store.putGroupName(groupMetaKey(10001, 20002), "测试群", time.Hour)

	removed, err := plugin.store.clearGroup(context.Background(), ctx, 10001, 20002)
	if !errors.Is(err, errStatsStore) {
		t.Fatalf("clearGroup error = %v, want errStatsStore", err)
	}
	if removed != 0 {
		t.Fatalf("removed = %d, want 0", removed)
	}
	if after := snapshotValues(store); !reflect.DeepEqual(after, before) {
		t.Fatalf("failed clear changed storage:\nbefore=%v\nafter=%v", before, after)
	}
	if store.writes != 0 {
		t.Fatalf("failed clear performed %d writes", store.writes)
	}
	if !plugin.store.cache.groupKnown(10001, 20002) || !plugin.store.cache.memberKnown(groupKey(10001, 20002), 30003) {
		t.Fatal("failed clear dropped index caches")
	}
	if _, ok := plugin.store.groupNameCached(groupMetaKey(10001, 20002)); !ok {
		t.Fatal("failed clear dropped the group-name cache")
	}

	// The confirmation handler must report the failure and keep every record.
	sender := &fakeSender{}
	confirm := masterContext(sender, faulty, "#确认清除统计")
	confirm.Permissions = sdk.Permissions{IsMaster: true, Masters: []int64{30003}}
	if _, err := plugin.confirmClear(context.Background(), confirm); err != nil {
		t.Fatalf("confirmClear: %v", err)
	}
	if text := sender.lastText(); !strings.Contains(text, "清除失败") {
		t.Fatalf("confirmClear reply = %q, want failure text", text)
	}
	if after := snapshotValues(store); !reflect.DeepEqual(after, before) {
		t.Fatalf("confirmClear changed storage on error:\nbefore=%v\nafter=%v", before, after)
	}
}

func TestClearGroupAbortsOnCorruptIndex(t *testing.T) {
	store := newMemStore()
	seedClearableGroup(t, store)
	corruptKey := groupKey(10001, 20002)
	store.mu.Lock()
	store.values[corruptKey] = []byte("{not json")
	store.mu.Unlock()
	before := snapshotValues(store)

	plugin := newTestPlugin(t, Options{})
	ctx := masterContext(&fakeSender{}, store, "#确认清除统计")
	plugin.store.cache.markGroup(10001, 20002)
	plugin.store.cache.markMembers(corruptKey, []int64{30003})
	plugin.store.putGroupName(groupMetaKey(10001, 20002), "测试群", time.Hour)

	removed, err := plugin.store.clearGroup(context.Background(), ctx, 10001, 20002)
	if !errors.Is(err, errCorruptRecord) {
		t.Fatalf("clearGroup error = %v, want errCorruptRecord", err)
	}
	if removed != 0 {
		t.Fatalf("removed = %d, want 0", removed)
	}
	if after := snapshotValues(store); !reflect.DeepEqual(after, before) {
		t.Fatalf("corrupt-index clear changed storage:\nbefore=%v\nafter=%v", before, after)
	}
	if store.writes != 0 {
		t.Fatalf("corrupt-index clear performed %d writes", store.writes)
	}
	if !plugin.store.cache.groupKnown(10001, 20002) || !plugin.store.cache.memberKnown(corruptKey, 30003) {
		t.Fatal("corrupt-index clear dropped index caches")
	}
	if _, ok := plugin.store.groupNameCached(groupMetaKey(10001, 20002)); !ok {
		t.Fatal("corrupt-index clear dropped the group-name cache")
	}
	// The tolerant display helper still degrades to an empty list.
	if members := groupMembers(context.Background(), ctx, 10001, 20002); len(members) != 0 {
		t.Fatalf("tolerant groupMembers = %v, want empty", members)
	}
}

func TestClearGroupMissingIndexIsIdempotent(t *testing.T) {
	store := newMemStore()
	// No g: index at all, only the residuals a wiped or never-indexed group can
	// leave behind: group meta and an account index that still lists the group.
	store.seed(t, groupMetaKey(10001, 20002), groupMetaRecord{Name: "测试群", At: testNow.Unix()})
	store.seed(t, accountKey(10001), accountIndex{Groups: []int64{20002, 20003}, EarliestUnix: testNow.Unix()})

	plugin := newTestPlugin(t, Options{})
	ctx := masterContext(&fakeSender{}, store, "#确认清除统计")
	plugin.store.cache.markGroup(10001, 20002)
	plugin.store.cache.markMembers(groupKey(10001, 20002), []int64{30003})
	plugin.store.putGroupName(groupMetaKey(10001, 20002), "测试群", time.Hour)

	removed, err := plugin.store.clearGroup(context.Background(), ctx, 10001, 20002)
	if err != nil || removed != 0 {
		t.Fatalf("clearGroup = %d,%v, want 0,nil", removed, err)
	}
	if raw := store.raw(t, groupMetaKey(10001, 20002)); len(raw) != 0 {
		t.Fatalf("gmeta survived missing-index clear: %s", raw)
	}
	var index accountIndex
	if raw := store.raw(t, accountKey(10001)); len(raw) == 0 {
		t.Fatal("account index was deleted instead of dropping only the group")
	} else if err := json.Unmarshal(raw, &index); err != nil {
		t.Fatalf("read account index: %v", err)
	}
	if containsID(index.Groups, 20002) || !containsID(index.Groups, 20003) {
		t.Fatalf("account index groups = %v, want 20002 removed and 20003 kept", index.Groups)
	}
	if plugin.store.cache.groupKnown(10001, 20002) || plugin.store.cache.memberKnown(groupKey(10001, 20002), 30003) {
		t.Fatal("missing-index clear kept index caches")
	}
	if _, ok := plugin.store.groupNameCached(groupMetaKey(10001, 20002)); ok {
		t.Fatal("missing-index clear kept the group-name cache")
	}
	if _, err := plugin.store.clearGroup(context.Background(), ctx, 10001, 20002); err != nil {
		t.Fatalf("second clearGroup on an empty group: %v", err)
	}
}
