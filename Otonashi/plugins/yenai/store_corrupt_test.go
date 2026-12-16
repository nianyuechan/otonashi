package yenai

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// casCountingStore counts CompareAndSwap attempts so corruption tests can prove
// no conditional write was ever attempted against a damaged record.
type casCountingStore struct {
	*fakeStore
	casCalls int
}

func (s *casCountingStore) CompareAndSwap(ctx context.Context, key string, expectedOld, newValue []byte, ttl time.Duration) (bool, error) {
	s.casCalls++
	return s.fakeStore.CompareAndSwap(ctx, key, expectedOld, newValue, ttl)
}

func TestCorruptAllowAndLedgerRecordsAreRefusedWithoutOverwrite(t *testing.T) {
	seeds := []struct {
		name      string
		allowRaw  []byte
		ledgerRaw []byte
	}{
		{"broken-json", []byte("{corrupt"), []byte("{corrupt")},
		{"json-null", []byte("null"), []byte("null")},
		{"empty", []byte(""), []byte("")},
		{"whitespace", []byte("   "), []byte("   ")},
		{"wrong-shape", []byte("[]"), []byte("{}")},
		{"scalar", []byte("123"), []byte("123")},
	}
	for _, seed := range seeds {
		t.Run("allow/"+seed.name, func(t *testing.T) {
			ctx := context.Background()
			base := newFakeStore()
			store := &casCountingStore{fakeStore: base}
			c := newContext(textEvent("#椰奶许可 用户 424242"), &fakeSender{}, base, newFakeConfig(map[string]any{"enabled": true}))
			c.Store = store
			if err := base.Set(ctx, allowKey(c), append([]byte(nil), seed.allowRaw...), 0); err != nil {
				t.Fatal(err)
			}
			store.casCalls = 0
			for _, add := range []bool{true, false} {
				changed, err := updateAllow(ctx, c, "用户", 424242, add)
				if changed || err == nil {
					t.Fatalf("updateAllow(add=%t) = %t/%v, want false/error", add, changed, err)
				}
				if !errors.Is(err, errAllowRecordCorrupt) {
					t.Fatalf("updateAllow(add=%t) error = %v, want errAllowRecordCorrupt", add, err)
				}
				for _, forbidden := range []string{"424242", "{corrupt", "null", "[]"} {
					if strings.Contains(err.Error(), forbidden) {
						t.Fatalf("updateAllow error leaked %q: %v", forbidden, err)
					}
				}
			}
			if store.casCalls != 0 {
				t.Fatalf("CompareAndSwap called %d times on a corrupt allow record", store.casCalls)
			}
			raw, err := base.Get(ctx, allowKey(c))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(raw, seed.allowRaw) {
				t.Fatalf("corrupt allow bytes changed: got %q want %q", raw, seed.allowRaw)
			}

			// The command reply stays controlled and never leaks the id or raw bytes.
			sender := &fakeSender{}
			cmdCtx := newContext(textEvent("#椰奶许可 用户 424242"), sender, base, newFakeConfig(map[string]any{"enabled": true}))
			cmdCtx.Store = store
			cmdCtx.Permissions.IsMaster = true
			result, err := (&assistantPlugin{}).handleAllowAdd(ctx, cmdCtx)
			if err != nil || result != sdk.Stop {
				t.Fatalf("handleAllowAdd result=%v error=%v", result, err)
			}
			if len(sender.outgoing) != 1 {
				t.Fatalf("handleAllowAdd outgoing = %d, want 1", len(sender.outgoing))
			}
			reply := textOf(sender.last())
			if !strings.Contains(reply, "白名单更新失败：白名单存储记录损坏，已拒绝覆盖") {
				t.Fatalf("handleAllowAdd reply = %q", reply)
			}
			for _, forbidden := range []string{"424242", "{corrupt", "null", "[]"} {
				if strings.Contains(reply, forbidden) {
					t.Fatalf("handleAllowAdd reply leaked %q: %q", forbidden, reply)
				}
			}
		})

		t.Run("ledger/"+seed.name, func(t *testing.T) {
			ctx := context.Background()
			base := newFakeStore()
			store := &casCountingStore{fakeStore: base}
			c := newContext(textEvent("#椰奶申请"), &fakeSender{}, base, newFakeConfig(map[string]any{"enabled": true}))
			c.Store = store
			if err := base.Set(ctx, requestKey(c), append([]byte(nil), seed.ledgerRaw...), 0); err != nil {
				t.Fatal(err)
			}
			store.casCalls = 0
			record := requestRecord{Kind: "friend", Flag: "flag-secret", Comment: "secret-comment", UserID: 888888, GroupID: 999999, At: 100}
			err := appendRequest(ctx, c, record, 30)
			if err == nil {
				t.Fatal("appendRequest accepted a corrupt ledger record")
			}
			if !errors.Is(err, errRequestLedgerCorrupt) {
				t.Fatalf("appendRequest error = %v, want errRequestLedgerCorrupt", err)
			}
			if got := sanitizedLedgerErr(err); got != errRequestLedgerCorrupt {
				t.Fatalf("sanitizedLedgerErr = %v, want errRequestLedgerCorrupt", got)
			}
			for _, forbidden := range []string{"888888", "999999", "secret-comment", "flag-secret", "{corrupt", "null", "[]"} {
				if strings.Contains(err.Error(), forbidden) {
					t.Fatalf("appendRequest error leaked %q: %v", forbidden, err)
				}
			}
			if store.casCalls != 0 {
				t.Fatalf("CompareAndSwap called %d times on a corrupt ledger record", store.casCalls)
			}
			raw, getErr := base.Get(ctx, requestKey(c))
			if getErr != nil {
				t.Fatal(getErr)
			}
			if !bytes.Equal(raw, seed.ledgerRaw) {
				t.Fatalf("corrupt ledger bytes changed: got %q want %q", raw, seed.ledgerRaw)
			}
		})
	}
}

func TestCorruptLedgerLogsSanitizedClassification(t *testing.T) {
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(previous)

	ctx := context.Background()
	base := newFakeStore()
	const corrupt = "{corrupt-ledger"
	if err := base.Set(ctx, "requests:1", []byte(corrupt), 0); err != nil {
		t.Fatal(err)
	}
	sender := &fakeSender{}
	c := newContext(textEvent(""), sender, base, newFakeConfig(map[string]any{"enabled": true, "notify_enabled": false}))
	c.Event.PostType = "request"
	c.Event.RequestType = "friend"
	c.Event.UserID = 888888
	c.Event.GroupID = 999999
	c.Event.Flag = "flag-secret"
	c.Event.Comment = "secret-comment"

	result, err := (&assistantPlugin{}).handleRequest(ctx, c)
	if err != nil {
		t.Fatalf("handleRequest error = %v", err)
	}
	if result != sdk.Next {
		t.Fatalf("handleRequest result = %v, want Next when notifications are off", result)
	}
	logged := buf.String()
	if !strings.Contains(logged, "yenai request ledger write failed") || !strings.Contains(logged, "request ledger record corrupt") {
		t.Fatalf("missing sanitized corrupt-ledger warning:\n%s", logged)
	}
	for _, secret := range []string{"888888", "999999", "secret-comment", "flag-secret", corrupt} {
		if strings.Contains(logged, secret) {
			t.Fatalf("log leaked %q:\n%s", secret, logged)
		}
	}
	raw, getErr := base.Get(ctx, "requests:1")
	if getErr != nil || string(raw) != corrupt {
		t.Fatalf("corrupt ledger changed after handleRequest: %q / %v", raw, getErr)
	}
}

func TestValidAllowAndEmptyLedgerStillAppend(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	c := newContext(textEvent("#椰奶许可 用户 333333"), &fakeSender{}, store, newFakeConfig(map[string]any{"enabled": true}))
	if err := store.Set(ctx, allowKey(c), []byte(`{"users":[111111],"groups":[222222]}`), 0); err != nil {
		t.Fatal(err)
	}
	changed, err := updateAllow(ctx, c, "用户", 333333, true)
	if err != nil || !changed {
		t.Fatalf("append to valid allow = %t/%v, want true/nil", changed, err)
	}
	state := readAllow(ctx, c)
	if len(state.Users) != 2 || state.Users[0] != 111111 || state.Users[1] != 333333 || len(state.Groups) != 1 || state.Groups[0] != 222222 {
		t.Fatalf("allow state after valid append = %+v", state)
	}

	ledgerCtx := newContext(textEvent("#椰奶申请"), &fakeSender{}, store, newFakeConfig(map[string]any{"enabled": true}))
	if err := store.Set(ctx, requestKey(ledgerCtx), []byte("[]"), 0); err != nil {
		t.Fatal(err)
	}
	if err := appendRequest(ctx, ledgerCtx, requestRecord{Kind: "friend", Flag: "flag-empty-seed", UserID: 500, At: 1}, 30); err != nil {
		t.Fatalf("append to empty ledger array = %v", err)
	}
	items := readRequests(ctx, ledgerCtx)
	if len(items) != 1 || items[0].Flag != "flag-empty-seed" {
		t.Fatalf("ledger after empty-array append = %+v", items)
	}
	if err := store.Set(ctx, requestKey(ledgerCtx), []byte(`[{"kind":"friend","flag":"flag-old","user_id":1,"at":1}]`), 0); err != nil {
		t.Fatal(err)
	}
	if err := appendRequest(ctx, ledgerCtx, requestRecord{Kind: "friend", Flag: "flag-new", UserID: 2, At: 2}, 30); err != nil {
		t.Fatalf("append to non-empty ledger = %v", err)
	}
	items = readRequests(ctx, ledgerCtx)
	if len(items) != 2 || items[0].Flag != "flag-old" || items[1].Flag != "flag-new" {
		t.Fatalf("ledger after non-empty append = %+v", items)
	}
}

func TestRequestNotificationReportsLedgerOutcomeTruthfully(t *testing.T) {
	const (
		storedSuffix      = "\n已登记，可在 #椰奶申请 查看；本插件不提供同意/拒绝。"
		writeFailedSuffix = "\n登记失败（记录未保存，#椰奶申请 暂不可查）；本插件不提供同意/拒绝。"
		unavailableSuffix = "\n未启用记录存储（#椰奶申请 暂不可查）；本插件不提供同意/拒绝。"
	)
	cfg := newFakeConfig(map[string]any{"enabled": true, "notify_enabled": true, "on_request": true})
	makeEvent := func() *sdk.Event {
		return &sdk.Event{PostType: "request", RequestType: "group", SubType: "invite", GroupID: 200, UserID: 300, Flag: "flag-invite", Comment: "please"}
	}

	t.Run("stored", func(t *testing.T) {
		store := newFakeStore()
		sender := &fakeSender{}
		c := newContext(makeEvent(), sender, store, cfg)
		result, err := (&assistantPlugin{}).handleRequest(context.Background(), c)
		if err != nil || result != sdk.Stop || len(sender.outgoing) != 1 {
			t.Fatalf("stored result=%v error=%v outgoing=%d, want Stop/nil/1", result, err, len(sender.outgoing))
		}
		text := textOf(sender.last())
		if !strings.HasSuffix(text, storedSuffix) {
			t.Fatalf("stored notification = %q, want stored suffix", text)
		}
	})

	t.Run("write-failed", func(t *testing.T) {
		base := newFakeStore()
		store := &failingCASStore{
			fakeStore: base,
			detail:    errors.New("disk says user 888888 group 999999 comment secret-comment flag flag-invite"),
		}
		sender := &fakeSender{}
		c := newContext(makeEvent(), sender, base, cfg)
		c.Store = store
		result, err := (&assistantPlugin{}).handleRequest(context.Background(), c)
		if err != nil || result != sdk.Stop || len(sender.outgoing) != 1 {
			t.Fatalf("write-failed result=%v error=%v outgoing=%d, want Stop/nil/1", result, err, len(sender.outgoing))
		}
		text := textOf(sender.last())
		if !strings.HasSuffix(text, writeFailedSuffix) {
			t.Fatalf("write-failed notification = %q, want write-failed suffix", text)
		}
		for _, forbidden := range []string{"已登记", "disk says", "flag-invite"} {
			if strings.Contains(text, forbidden) {
				t.Fatalf("write-failed notification contains %q: %q", forbidden, text)
			}
		}
	})

	t.Run("corrupt-ledger", func(t *testing.T) {
		ctx := context.Background()
		base := newFakeStore()
		const corrupt = "{corrupt-ledger"
		if err := base.Set(ctx, "requests:1", []byte(corrupt), 0); err != nil {
			t.Fatal(err)
		}
		sender := &fakeSender{}
		c := newContext(makeEvent(), sender, base, cfg)
		result, err := (&assistantPlugin{}).handleRequest(ctx, c)
		if err != nil || result != sdk.Stop || len(sender.outgoing) != 1 {
			t.Fatalf("corrupt-ledger result=%v error=%v outgoing=%d, want Stop/nil/1", result, err, len(sender.outgoing))
		}
		text := textOf(sender.last())
		if !strings.HasSuffix(text, writeFailedSuffix) || strings.Contains(text, "已登记") || strings.Contains(text, corrupt) || strings.Contains(text, "flag-invite") {
			t.Fatalf("corrupt-ledger notification = %q", text)
		}
		raw, getErr := base.Get(ctx, "requests:1")
		if getErr != nil || string(raw) != corrupt {
			t.Fatalf("corrupt ledger changed: %q / %v", raw, getErr)
		}
	})

	t.Run("no-store", func(t *testing.T) {
		base := newFakeStore()
		sender := &fakeSender{}
		c := newContext(makeEvent(), sender, base, cfg)
		c.Store = nil
		result, err := (&assistantPlugin{}).handleRequest(context.Background(), c)
		if err != nil || result != sdk.Stop || len(sender.outgoing) != 1 {
			t.Fatalf("no-store result=%v error=%v outgoing=%d, want Stop/nil/1", result, err, len(sender.outgoing))
		}
		text := textOf(sender.last())
		if !strings.HasSuffix(text, unavailableSuffix) || strings.Contains(text, "已登记") {
			t.Fatalf("no-store notification = %q, want unavailable suffix", text)
		}
	})
}
