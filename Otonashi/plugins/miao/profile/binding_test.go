package profile

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type bindingHarness struct {
	router   *profileTestRouter
	store    *profileTestStore
	provider *profileListTestProvider
}

func newBindingHarness(t *testing.T) bindingHarness {
	t.Helper()
	root := writeProfilePluginResources(t)
	provider := &profileListTestProvider{listData: profileListCommandData(profileListCommandChar(1407, "遐蝶", 1))}
	instance := New(Options{Provider: provider, ResourceRoot: root, CacheTTL: time.Hour})
	router := &profileTestRouter{}
	if err := instance.Register(router); err != nil {
		t.Fatal(err)
	}
	if err := instance.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return bindingHarness{router: router, store: &profileTestStore{}, provider: provider}
}

func (h bindingHarness) handle(t *testing.T, id, text string) (*profileTestSender, sdk.Result, error) {
	t.Helper()
	return h.handleWithStore(t, h.store, id, text)
}

func (h bindingHarness) handleWithStore(t *testing.T, store sdk.KVStore, id, text string) (*profileTestSender, sdk.Result, error) {
	t.Helper()
	handler, ok := h.router.handlers[id]
	if !ok {
		t.Fatalf("rule %s is not registered", id)
	}
	sender := &profileTestSender{}
	result, err := handler(context.Background(), &sdk.Context{
		Event:   &sdk.Event{SelfID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group", Message: []sdk.Segment{sdk.Text(text)}},
		Runtime: sdk.RuntimeContext{AccountID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group"},
		Sender:  sender, Render: profileFailingRenderer{}, Store: store,
	})
	return sender, result, err
}

func (h bindingHarness) replyText(t *testing.T, id, text string) string {
	t.Helper()
	sender, result, err := h.handle(t, id, text)
	if err != nil || result != sdk.Stop {
		t.Fatalf("%s %q result=%v error=%v", id, text, result, err)
	}
	if len(sender.outgoing) == 0 {
		t.Fatalf("%s %q sent no reply", id, text)
	}
	var builder strings.Builder
	for _, outgoing := range sender.outgoing {
		for _, segment := range outgoing.Message {
			if value, ok := segment.Data["text"].(string); ok {
				builder.WriteString(value)
			}
		}
	}
	return builder.String()
}

func TestBindThenRefreshWithoutUID(t *testing.T) {
	h := newBindingHarness(t)
	reply := h.replyText(t, "miao.profile.bind", "#绑定100000001")
	if !strings.Contains(reply, "100000001") || !strings.Contains(reply, "绑定 Uid") {
		t.Fatalf("bind reply = %q, want the uid list", reply)
	}
	h.replyText(t, "miao.profile.refresh", "#更新面板")
	if len(h.provider.listCalls) != 1 || h.provider.listCalls[0].UID != "100000001" || h.provider.listCalls[0].Game != "gs" {
		t.Fatalf("refresh after bind used calls = %+v", h.provider.listCalls)
	}
}

func TestBindStarRailThenRefreshWithoutUID(t *testing.T) {
	h := newBindingHarness(t)
	h.replyText(t, "miao.profile.bind", "#星铁绑定100000002")
	h.replyText(t, "miao.profile.refresh", "*更新面板")
	if len(h.provider.listCalls) != 1 || h.provider.listCalls[0].UID != "100000002" || h.provider.listCalls[0].Game != "sr" {
		t.Fatalf("star rail refresh calls = %+v", h.provider.listCalls)
	}
}

func TestBindMultipleSwitchAndDelete(t *testing.T) {
	h := newBindingHarness(t)
	h.replyText(t, "miao.profile.bind", "#绑定100000001")
	h.replyText(t, "miao.profile.bind", "#绑定123456789")
	list := h.replyText(t, "miao.profile.uid", "#uid")
	if !strings.Contains(list, "1: 100000001 (绑定 Uid)") || !strings.Contains(list, "2: 123456789 (绑定 Uid) ☑") {
		t.Fatalf("uid list after two binds = %q", list)
	}
	switched := h.replyText(t, "miao.profile.uid", "#uid1")
	if !strings.Contains(switched, "1: 100000001 (绑定 Uid) ☑") {
		t.Fatalf("uid switch = %q, want the first uid current", switched)
	}
	deleted := h.replyText(t, "miao.profile.uid_delete", "#删除uid2")
	if strings.Contains(deleted, "123456789 (绑定 Uid)") {
		t.Fatalf("uid delete left the removed uid: %q", deleted)
	}
	h.replyText(t, "miao.profile.refresh", "#更新面板")
	if len(h.provider.listCalls) != 1 || h.provider.listCalls[0].UID != "100000001" {
		t.Fatalf("refresh after delete calls = %+v", h.provider.listCalls)
	}
}

func TestUnbindClearsBinding(t *testing.T) {
	h := newBindingHarness(t)
	h.replyText(t, "miao.profile.bind", "#绑定100000001")
	h.replyText(t, "miao.profile.unbind", "#解绑")
	reply := h.replyText(t, "miao.profile.refresh", "#更新面板")
	if !strings.Contains(reply, "请先发送【#绑定+你的UID】") {
		t.Fatalf("refresh after unbind = %q, want the bind prompt", reply)
	}
	if len(h.provider.listCalls) != 0 {
		t.Fatalf("unbound refresh still called the provider: %+v", h.provider.listCalls)
	}
}

func TestBindPromptAndInvalidUID(t *testing.T) {
	h := newBindingHarness(t)
	cases := []struct {
		text string
		want string
	}{
		{"#绑定uid", "请发送绑定的原神uid"},
		{"#星铁绑定uid", "请发送绑定的星铁uid"},
		{"#绑定abc", "原神UID输入错误"},
		{"#星铁绑定abc", "星铁UID输入错误"},
	}
	for _, testCase := range cases {
		sender, result, err := h.handle(t, "miao.profile.bind", testCase.text)
		if err != nil || result != sdk.Stop {
			t.Fatalf("bind %q result=%v error=%v", testCase.text, result, err)
		}
		segments := sender.outgoing[0].Message
		if segments[0].Type != "at" || segments[0].Data["qq"] != "20000" {
			t.Fatalf("bind %q did not at the sender: %+v", testCase.text, segments)
		}
		if !strings.Contains(h.replyText(t, "miao.profile.bind", testCase.text), testCase.want) {
			t.Fatalf("bind %q reply misses %q", testCase.text, testCase.want)
		}
	}
}

func TestUIDListWhenEmpty(t *testing.T) {
	h := newBindingHarness(t)
	reply := h.replyText(t, "miao.profile.uid", "#uid")
	for _, want := range []string{"【原神 (#uid)】", "暂无，通过#绑定123456789来绑定UID", "【星穹铁道 (*uid)】", "暂无，通过*绑定123456789来绑定UID"} {
		if !strings.Contains(reply, want) {
			t.Fatalf("empty uid list misses %q: %q", want, reply)
		}
	}
}

func TestUIDSwitchAndDeleteErrors(t *testing.T) {
	h := newBindingHarness(t)
	h.replyText(t, "miao.profile.bind", "#绑定100000001")
	if reply := h.replyText(t, "miao.profile.uid", "#uid5"); !strings.Contains(reply, "uid序号输入错误") {
		t.Fatalf("uid switch out of range = %q", reply)
	}
	if reply := h.replyText(t, "miao.profile.uid_delete", "#删除uid"); !strings.Contains(reply, "删除uid请带上序号") {
		t.Fatalf("uid delete without index = %q", reply)
	}
}

// bindingHookStore intercepts Get calls so a test can simulate a concurrent
// writer landing between the snapshot read and the mutateBinding CAS attempt.
type bindingHookStore struct {
	*profileTestStore
	mu    sync.Mutex
	gets  int
	onGet func(getNumber int, store *profileTestStore)
}

func (s *bindingHookStore) Get(ctx context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	s.gets++
	getNumber := s.gets
	hook := s.onGet
	s.mu.Unlock()
	if hook != nil {
		hook(getNumber, s.profileTestStore)
	}
	return s.profileTestStore.Get(ctx, key)
}

func TestDeleteNonCurrentKeepsSelectedUID(t *testing.T) {
	h := newBindingHarness(t)
	h.replyText(t, "miao.profile.bind", "#绑定100000001")
	h.replyText(t, "miao.profile.bind", "#绑定100000002")
	h.replyText(t, "miao.profile.bind", "#绑定100000003")
	switched := h.replyText(t, "miao.profile.uid", "#uid2")
	if !strings.Contains(switched, "2: 100000002 (绑定 Uid) ☑") {
		t.Fatalf("uid switch = %q, want the second uid current", switched)
	}
	afterDelete := h.replyText(t, "miao.profile.uid_delete", "#删除uid1")
	if strings.Contains(afterDelete, "100000001") {
		t.Fatalf("deleted uid is still listed: %q", afterDelete)
	}
	if !strings.Contains(afterDelete, "1: 100000002 (绑定 Uid) ☑") || !strings.Contains(afterDelete, "2: 100000003 (绑定 Uid)") {
		t.Fatalf("uid list after deleting the first entry = %q, want 100000002 still current", afterDelete)
	}
	h.replyText(t, "miao.profile.refresh", "#更新面板")
	if len(h.provider.listCalls) != 1 || h.provider.listCalls[0].UID != "100000002" {
		t.Fatalf("refresh after deleting a preceding uid used calls = %+v, want 100000002", h.provider.listCalls)
	}
	// Deleting the currently selected entry falls back to the first remaining UID.
	deletedCurrent := h.replyText(t, "miao.profile.uid_delete", "#删除uid1")
	if !strings.Contains(deletedCurrent, "1: 100000003 (绑定 Uid) ☑") || strings.Contains(deletedCurrent, "100000002 (绑定 Uid)") {
		t.Fatalf("uid list after deleting the current entry = %q, want 100000003 current", deletedCurrent)
	}
	h.replyText(t, "miao.profile.refresh", "#更新面板")
	if len(h.provider.listCalls) != 2 || h.provider.listCalls[1].UID != "100000003" {
		t.Fatalf("refresh after deleting the current uid used calls = %+v, want 100000003", h.provider.listCalls)
	}
}

func TestUIDDeleteStaleIndexDoesNotRemoveStandIn(t *testing.T) {
	h := newBindingHarness(t)
	key := profileBindingStoreKey("gs", 10000, 20000)
	h.store.values = map[string][]byte{key: []byte(`{"uids":["100000001","100000002","100000003"],"main":1}`)}
	store := &bindingHookStore{profileTestStore: h.store}
	store.onGet = func(getNumber int, base *profileTestStore) {
		if getNumber == 2 {
			// A concurrent writer removed the locked second UID before the CAS retry.
			_ = base.Set(context.Background(), key, []byte(`{"uids":["100000001","100000003"],"main":0}`), 0)
		}
	}
	sender, result, err := h.handleWithStore(t, store, "miao.profile.uid_delete", "#删除uid2")
	if err != nil || result != sdk.Stop {
		t.Fatalf("delete result=%v error=%v, want Stop/nil", result, err)
	}
	if text := profileOutgoingText(sender); !strings.Contains(text, "该 UID 绑定已变更，请先发送 #uid 查看最新列表。") {
		t.Fatalf("delete reply = %q, want the target-changed notice", text)
	}
	raw, getErr := h.store.Get(context.Background(), key)
	if getErr != nil || string(raw) != `{"uids":["100000001","100000003"],"main":0}` {
		t.Fatalf("binding after stale delete = %s / %v, want the stand-in uid intact", raw, getErr)
	}
}

func TestUIDDeleteRelocatesTargetAfterConcurrentReorder(t *testing.T) {
	h := newBindingHarness(t)
	key := profileBindingStoreKey("gs", 10000, 20000)
	h.store.values = map[string][]byte{key: []byte(`{"uids":["100000001","100000002","100000003"],"main":2}`)}
	store := &bindingHookStore{profileTestStore: h.store}
	store.onGet = func(getNumber int, base *profileTestStore) {
		if getNumber == 2 {
			// Another writer removed the first UID: the locked 100000002 is now at index 1.
			_ = base.Set(context.Background(), key, []byte(`{"uids":["100000002","100000003"],"main":1}`), 0)
		}
	}
	sender, result, err := h.handleWithStore(t, store, "miao.profile.uid_delete", "#删除uid2")
	if err != nil || result != sdk.Stop {
		t.Fatalf("delete result=%v error=%v, want Stop/nil", result, err)
	}
	if text := profileOutgoingText(sender); strings.Contains(text, "100000002 (绑定 Uid)") || !strings.Contains(text, "100000003 (绑定 Uid) ☑") {
		t.Fatalf("uid list after reordered delete = %q, want only 100000003 current", text)
	}
	raw, getErr := h.store.Get(context.Background(), key)
	if getErr != nil || string(raw) != `{"uids":["100000003"],"main":0}` {
		t.Fatalf("binding after reordered delete = %s / %v, want only the third uid left", raw, getErr)
	}
}

func TestUIDSwitchRelocatesTargetAfterConcurrentReorder(t *testing.T) {
	h := newBindingHarness(t)
	key := profileBindingStoreKey("gs", 10000, 20000)
	h.store.values = map[string][]byte{key: []byte(`{"uids":["100000001","100000002","100000003"],"main":2}`)}
	store := &bindingHookStore{profileTestStore: h.store}
	store.onGet = func(getNumber int, base *profileTestStore) {
		if getNumber == 2 {
			_ = base.Set(context.Background(), key, []byte(`{"uids":["100000002","100000003"],"main":1}`), 0)
		}
	}
	sender, result, err := h.handleWithStore(t, store, "miao.profile.uid", "#uid2")
	if err != nil || result != sdk.Stop {
		t.Fatalf("switch result=%v error=%v, want Stop/nil", result, err)
	}
	if text := profileOutgoingText(sender); !strings.Contains(text, "1: 100000002 (绑定 Uid) ☑") {
		t.Fatalf("uid list after reordered switch = %q, want 100000002 current", text)
	}
	raw, getErr := h.store.Get(context.Background(), key)
	if getErr != nil || string(raw) != `{"uids":["100000002","100000003"],"main":0}` {
		t.Fatalf("binding after reordered switch = %s / %v, want main=0 for 100000002", raw, getErr)
	}
}

func TestCorruptBindingRecordIsNeverOverwritten(t *testing.T) {
	key := profileBindingStoreKey("gs", 10000, 20000)
	for _, tc := range []struct {
		name string
		seed []byte
	}{
		{"broken-json", []byte("{broken")},
		{"json-null", []byte("null")},
		{"empty", []byte("")},
		{"whitespace", []byte("   ")},
		{"garbage", []byte("not-a-uid")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newBindingHarness(t)
			h.store.values = map[string][]byte{key: append([]byte(nil), tc.seed...)}
			for _, command := range []struct{ id, text string }{
				{"miao.profile.bind", "#绑定100000009"},
				{"miao.profile.uid_delete", "#删除uid1"},
				{"miao.profile.unbind", "#解绑"},
			} {
				_, result, err := h.handle(t, command.id, command.text)
				if err == nil {
					t.Fatalf("%s %q accepted a corrupt record", command.id, command.text)
				}
				if result != sdk.Stop {
					t.Fatalf("%s %q result = %v, want Stop", command.id, command.text, result)
				}
				if !errors.Is(err, errCorruptBinding) {
					t.Fatalf("%s %q error = %v, want errCorruptBinding", command.id, command.text, err)
				}
				for _, forbidden := range []string{"100000009", "{broken", "not-a-uid"} {
					if strings.Contains(err.Error(), forbidden) {
						t.Fatalf("%s %q error leaked %q: %v", command.id, command.text, forbidden, err)
					}
				}
				raw, getErr := h.store.Get(context.Background(), key)
				if getErr != nil {
					t.Fatalf("read binding after %s: %v", command.id, getErr)
				}
				if !bytes.Equal(raw, tc.seed) {
					t.Fatalf("corrupt bytes changed after %s: got %q want %q", command.id, raw, tc.seed)
				}
			}
		})
	}
}

func TestLegacyBareBindingStillWorks(t *testing.T) {
	h := newBindingHarness(t)
	h.store.values = map[string][]byte{"profile-bind:v1:10000:20000:gs": []byte("100000001")}
	h.replyText(t, "miao.profile.refresh", "#更新面板")
	if len(h.provider.listCalls) != 1 || h.provider.listCalls[0].UID != "100000001" {
		t.Fatalf("legacy binding refresh calls = %+v", h.provider.listCalls)
	}
}
