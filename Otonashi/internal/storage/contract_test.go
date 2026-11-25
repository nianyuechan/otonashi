package storage

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// assertKVContract 是真实 SQLite（临时文件）与 Memory 内存 fake 共同执行的
// 同一组 SDK 语义断言。它防住的退化包括：命名空间串扰、覆盖写没有原子替换
// TTL、返回字节与存储内别名、缺失键返回 nil,nil、Delete 不幂等、非法键/TTL
// 未被类型化拒绝、context 取消/超时被塌成其他哨兵、关闭后仍可写、错误文本
// 回显 key/value。任一侧偏离这些语义都会在这里失败。
//
// setClock 用于把后端时钟拨到指定时刻；SQLite 与 Memory 的可测时钟字段都在
// 本包内，由各 runner 注入。
func assertKVContract(t *testing.T, backend Backend, setClock func(time.Time)) {
	t.Helper()
	ctx := context.Background()
	base := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	setClock(base)

	a := backend.Scope("contract:a")
	b := backend.Scope("contract")

	// 基本读写；nil 值按空字节串存储，Get 返回长度 0 的空切片而不是缺失。
	if err := a.Set(ctx, "basic", []byte("roundtrip"), 0); err != nil {
		t.Fatal(err)
	}
	if got, err := a.Get(ctx, "basic"); err != nil || string(got) != "roundtrip" {
		t.Fatalf("basic Get = %q, %v", got, err)
	}
	if err := a.Set(ctx, "empty", nil, 0); err != nil {
		t.Fatal(err)
	}
	if got, err := a.Get(ctx, "empty"); err != nil || len(got) != 0 {
		t.Fatalf("nil value = %q, %v", got, err)
	}

	// 命名空间隔离：b 读不到 a 的键，写自己的键不影响 a。
	if _, err := b.Get(ctx, "basic"); !errors.Is(err, sdk.ErrKeyNotFound) {
		t.Fatalf("namespace isolation read = %v", err)
	}
	if err := b.Set(ctx, "basic", []byte("other"), 0); err != nil {
		t.Fatal(err)
	}
	if got, err := a.Get(ctx, "basic"); err != nil || string(got) != "roundtrip" {
		t.Fatalf("cross-scope overwrite = %q, %v", got, err)
	}

	// 返回字节归调用方所有：改掉读出的切片不影响存储内的值。
	got, err := a.Get(ctx, "basic")
	if err != nil {
		t.Fatal(err)
	}
	got[0] = 'X'
	if again, err := a.Get(ctx, "basic"); err != nil || string(again) != "roundtrip" {
		t.Fatalf("returned bytes alias storage: %q, %v", again, err)
	}

	// 覆盖写原子替换值与 TTL：旧键带 1 小时 TTL，随后以零 TTL 覆盖；把时钟拨到
	// 旧 TTL 本应过期的时刻，新值仍在，说明过期时间被一并清掉。
	if err := a.Set(ctx, "ttl", []byte("old"), time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := a.Set(ctx, "ttl", []byte("new"), 0); err != nil {
		t.Fatal(err)
	}
	setClock(base.Add(2 * time.Hour))
	if got, err := a.Get(ctx, "ttl"); err != nil || string(got) != "new" {
		t.Fatalf("zero-TTL overwrite did not clear expiry: %q, %v", got, err)
	}
	setClock(base)

	// 零 TTL 永久：时钟大幅推进后仍然可读。
	if err := a.Set(ctx, "forever", []byte("permanent"), 0); err != nil {
		t.Fatal(err)
	}
	setClock(base.Add(24 * time.Hour))
	if got, err := a.Get(ctx, "forever"); err != nil || string(got) != "permanent" {
		t.Fatalf("zero TTL expired: %q, %v", got, err)
	}
	setClock(base)

	// 正 TTL 到期后按缺失处理。
	if err := a.Set(ctx, "ephemeral", []byte("brief"), time.Hour); err != nil {
		t.Fatal(err)
	}
	setClock(base.Add(2 * time.Hour))
	if _, err := a.Get(ctx, "ephemeral"); !errors.Is(err, sdk.ErrKeyNotFound) {
		t.Fatalf("expired key = %v", err)
	}
	setClock(base)

	// 负 TTL 非法，且不得改动既有状态。
	if err := a.Set(ctx, "basic", []byte("mutated"), -time.Second); !errors.Is(err, sdk.ErrInvalidTTL) {
		t.Fatalf("negative TTL = %v", err)
	}
	if got, err := a.Get(ctx, "basic"); err != nil || string(got) != "roundtrip" {
		t.Fatalf("invalid Set altered state: %q, %v", got, err)
	}

	// 缺失键永远返回 ErrKeyNotFound，绝不返回 nil, nil。
	if _, err := a.Get(ctx, "missing"); !errors.Is(err, sdk.ErrKeyNotFound) {
		t.Fatalf("missing key = %v", err)
	}

	// Delete 幂等，且不跨命名空间。
	if err := a.Delete(ctx, "basic"); err != nil {
		t.Fatal(err)
	}
	if err := a.Delete(ctx, "basic"); err != nil {
		t.Fatalf("delete not idempotent: %v", err)
	}
	if _, err := a.Get(ctx, "basic"); !errors.Is(err, sdk.ErrKeyNotFound) {
		t.Fatalf("deleted key = %v", err)
	}
	if got, err := b.Get(ctx, "basic"); err != nil || string(got) != "other" {
		t.Fatalf("delete crossed scope: %q, %v", got, err)
	}

	// 空键与超长键（>1024 字节）在 Get/Set/Delete 上都返回 ErrInvalidKey；
	// 错误文本不回显键内容。
	longKey := strings.Repeat("x", 1025)
	for _, key := range []string{"", longKey} {
		if _, err := a.Get(ctx, key); !errors.Is(err, sdk.ErrInvalidKey) {
			t.Fatalf("invalid Get key %q = %v", key, err)
		}
		if err := a.Set(ctx, key, []byte("v"), 0); !errors.Is(err, sdk.ErrInvalidKey) {
			t.Fatalf("invalid Set key %q = %v", key, err)
		}
		if err := a.Delete(ctx, key); !errors.Is(err, sdk.ErrInvalidKey) {
			t.Fatalf("invalid Delete key %q = %v", key, err)
		}
	}
	if _, err := a.Get(ctx, longKey); !errors.Is(err, sdk.ErrInvalidKey) || strings.Contains(err.Error(), longKey) {
		t.Fatalf("invalid-key error leaked the key: %v", err)
	}

	// 上下文取消：原样返回 context.Canceled，不塌成缺失或不可用。
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := a.Set(canceled, "cancel-write", nil, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Set = %v", err)
	}
	if _, err := a.Get(canceled, "cancel-write"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Get = %v", err)
	}
	if err := a.Delete(canceled, "cancel-write"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Delete = %v", err)
	}

	// 上下文超时：已到期的 context 原样返回 context.DeadlineExceeded。截止时刻
	// 必须取绝对过去时间——后端可测时钟只影响 TTL 判定，不会推进真实 context。
	expired, cancelExpired := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancelExpired()
	if _, err := a.Get(expired, "cancel-write"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expired Get = %v", err)
	}
	if err := a.Set(expired, "expired-write", nil, 0); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expired Set = %v", err)
	}

	// 关闭后所有操作返回 ErrStoreClosed。
	if err := backend.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Get(ctx, "forever"); !errors.Is(err, sdk.ErrStoreClosed) {
		t.Fatalf("closed Get = %v", err)
	}
	if err := a.Set(ctx, "late", nil, 0); !errors.Is(err, sdk.ErrStoreClosed) {
		t.Fatalf("closed Set = %v", err)
	}
	if err := a.Delete(ctx, "forever"); !errors.Is(err, sdk.ErrStoreClosed) {
		t.Fatalf("closed Delete = %v", err)
	}
}

// TestSQLiteKVContract 在临时目录的真实 SQLite 文件上跑共享契约，证明分层
// 重构后读写、TTL、错误分类与隔离语义与既有测试一致；没有这条测试，分层
// 重构可能悄悄改变路径校验或错误归类而不被发现。
func TestSQLiteKVContract(t *testing.T) {
	sqlite := openTestStore(t, filepath.Join(t.TempDir(), "contract.sqlite"))
	base := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	sqlite.setClock(func() time.Time { return base })
	assertKVContract(t, sqlite, func(now time.Time) {
		base = now
		sqlite.setClock(func() time.Time { return base })
	})
}

// TestMemoryKVContract 在内存 fake 上跑同一组契约，证明 fake 与真实后端
// 语义对齐；上层测试可以直接 NewMemory 注入，不必落 SQLite 文件。若 fake
// 漏实现某条哨兵错误或字节拷贝，本用例先于上层测试失败。
func TestMemoryKVContract(t *testing.T) {
	mem := NewMemory()
	base := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	mem.now = func() time.Time { return base }
	assertKVContract(t, mem, func(now time.Time) {
		base = now
		mem.now = func() time.Time { return base }
	})
}
