package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func openTestStore(t *testing.T, path string) *SQLite {
	t.Helper()
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
		// Reclaim the store directory before testing's TempDir cleanup: a
		// just-closed SQLite file can stay delete-pending on Windows and make
		// the later RemoveAll fail with "The directory is not empty".
		removeTestTree(t, filepath.Dir(path))
	})
	return s
}

func TestSQLitePersistenceNamespacesAndValueOwnership(t *testing.T) {
	path := filepath.Join(t.TempDir(), "子目录", "状态 #100%.sqlite")
	s := openTestStore(t, path)
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Path() != abs {
		t.Fatalf("Path() = %q, want %q", s.Path(), abs)
	}
	ctx := context.Background()
	a, b := s.Scope("plugin:a"), s.Scope("plugin")
	for key, value := range map[string][]byte{"key": []byte("durable"), "empty": nil, "v1:key": []byte("opaque")} {
		if err := a.Set(ctx, key, value, 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.Get(ctx, "a:v1:key"); !errors.Is(err, sdk.ErrKeyNotFound) {
		t.Fatalf("namespace escape = %v", err)
	}
	if err := b.Set(ctx, "key", []byte("other"), 0); err != nil {
		t.Fatal(err)
	}
	value, err := a.Get(ctx, "key")
	if err != nil || string(value) != "durable" {
		t.Fatalf("Get = %q, %v", value, err)
	}
	value[0] = 'X'
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTestStore(t, path)
	for plugin, expected := range map[string]string{"plugin:a": "durable", "plugin": "other"} {
		got, err := s.Scope(plugin).Get(ctx, "key")
		if err != nil || string(got) != expected {
			t.Fatalf("reopened %s = %q, %v", plugin, got, err)
		}
	}
	if got, err := s.Scope("plugin:a").Get(ctx, "empty"); err != nil || len(got) != 0 {
		t.Fatalf("empty value treated as missing: %q, %v", got, err)
	}
	if err := s.Scope("plugin").Delete(ctx, "key"); err != nil {
		t.Fatal(err)
	}
	if err := s.Scope("plugin").Delete(ctx, "key"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Scope("plugin:a").Get(ctx, "key"); err != nil {
		t.Fatal("deletion crossed namespaces", err)
	}
}

func TestSQLiteTTLReplacementAndExpiryAfterRestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	s := openTestStore(t, path)
	now := time.Date(2026, 11, 14, 1, 0, 0, 0, time.UTC)
	s.setClock(func() time.Time { return now })
	kv := s.Scope("test")
	if err := kv.Set(ctx, "expires", []byte("short"), time.Second); err != nil {
		t.Fatal(err)
	}
	if err := kv.Set(ctx, "retained", []byte("old"), time.Second); err != nil {
		t.Fatal(err)
	}
	if err := kv.Set(ctx, "retained", []byte("new"), 0); err != nil {
		t.Fatal(err)
	}
	if err := kv.Set(ctx, "tiny", []byte("tiny"), time.Nanosecond); err != nil {
		t.Fatal(err)
	}
	if _, err := kv.Get(ctx, "tiny"); err != nil {
		t.Fatal("positive TTL expired early", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTestStore(t, path)
	now = now.Add(time.Second)
	s.setClock(func() time.Time { return now })
	kv = s.Scope("test")
	for _, key := range []string{"expires", "tiny"} {
		if _, err := kv.Get(ctx, key); !errors.Is(err, sdk.ErrKeyNotFound) {
			t.Fatalf("expired %s = %v", key, err)
		}
	}
	var rows int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM yzgo_plugin_kv").Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("lazy TTL cleanup: rows=%d err=%v", rows, err)
	}
	if value, err := kv.Get(ctx, "retained"); err != nil || string(value) != "new" {
		t.Fatalf("zero TTL did not clear old expiry: %q %v", value, err)
	}
	if err := kv.Set(ctx, "retained", []byte("bad"), -time.Second); !errors.Is(err, sdk.ErrInvalidTTL) {
		t.Fatalf("negative TTL = %v", err)
	}
	if value, err := kv.Get(ctx, "retained"); err != nil || string(value) != "new" {
		t.Fatal("invalid Set altered existing state")
	}
}

func TestSQLiteFailuresDoNotMasqueradeAsMissing(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	kv := s.Scope("test")
	for _, key := range []string{"", strings.Repeat("x", 1025)} {
		if _, err := kv.Get(ctx, key); !errors.Is(err, sdk.ErrInvalidKey) {
			t.Fatalf("invalid key = %v", err)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := kv.Set(canceled, "key", nil, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled write = %v", err)
	}
	if _, err := s.db.Exec("DROP TABLE yzgo_plugin_kv"); err != nil {
		t.Fatal(err)
	}
	if _, err := kv.Get(ctx, "sensitive-key"); !errors.Is(err, sdk.ErrStoreUnavailable) || strings.Contains(err.Error(), "sensitive-key") {
		t.Fatalf("backend failure = %v", err)
	}
	if err := kv.Set(ctx, "key", []byte("sensitive-value"), 0); !errors.Is(err, sdk.ErrStoreUnavailable) || strings.Contains(err.Error(), "sensitive-value") {
		t.Fatalf("backend write failure = %v", err)
	}
	if err := kv.Delete(ctx, "key"); !errors.Is(err, sdk.ErrStoreUnavailable) {
		t.Fatalf("backend delete failure = %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := kv.Get(ctx, "key"); !errors.Is(err, sdk.ErrStoreClosed) {
		t.Fatalf("closed store = %v", err)
	}
	if _, err := Open(ctx, t.TempDir()); !errors.Is(err, sdk.ErrStoreUnavailable) {
		t.Fatalf("directory accepted as database: %v", err)
	}
	corrupt := filepath.Join(t.TempDir(), "corrupt.sqlite")
	if err := os.WriteFile(corrupt, []byte("not a sqlite database"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(ctx, corrupt); !errors.Is(err, sdk.ErrStoreUnavailable) {
		t.Fatalf("corrupt database accepted: %v", err)
	}
}

func TestSQLiteConcurrentWrites(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "state.sqlite"))
	kv := s.Scope("test")
	var wg sync.WaitGroup
	for i := range 24 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			key := fmt.Sprintf("key-%d", i)
			if err := kv.Set(context.Background(), key, []byte(key), 0); err != nil {
				t.Error(err)
				return
			}
			if got, err := kv.Get(context.Background(), key); err != nil || string(got) != key {
				t.Errorf("concurrent read = %q, %v", got, err)
			}
		}()
	}
	wg.Wait()
}

// TestSQLiteDefaultsToWALNormal 验证默认后端就是 WAL + synchronous(NORMAL) +
// busy_timeout(5000)，且旧的实验环境变量不再改变行为。默认多连接下 WAL 允许
// 读写并行，NORMAL 去掉每次提交的全盘刷盘。
func TestSQLiteDefaultsToWALNormal(t *testing.T) {
	t.Setenv("YZGO_STORAGE_EXPERIMENT", "wal-normal") // must be ignored
	store := openTestStore(t, filepath.Join(t.TempDir(), "default.sqlite"))

	var mode string
	if err := store.db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatalf("read journal_mode: %v", err)
	}
	if mode != "wal" {
		t.Fatalf("journal_mode = %q, want wal", mode)
	}
	var synchronous int
	if err := store.db.QueryRow("PRAGMA synchronous").Scan(&synchronous); err != nil {
		t.Fatalf("read synchronous: %v", err)
	}
	if synchronous != 1 {
		t.Fatalf("synchronous = %d, want 1 (NORMAL)", synchronous)
	}
	var busyTimeout int
	if err := store.db.QueryRow("PRAGMA busy_timeout").Scan(&busyTimeout); err != nil {
		t.Fatalf("read busy_timeout: %v", err)
	}
	if busyTimeout != 5000 {
		t.Fatalf("busy_timeout = %d, want 5000", busyTimeout)
	}

	scope := store.Scope("probe")
	if err := scope.Set(context.Background(), "k", []byte("v"), 0); err != nil {
		t.Fatalf("store write: %v", err)
	}
	value, err := scope.Get(context.Background(), "k")
	if err != nil || string(value) != "v" {
		t.Fatalf("store read = %q, %v", value, err)
	}
}

// captureHandler 把日志记录留在内存里，供断言告警内容使用。
type captureHandler struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *captureHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *captureHandler) Handle(_ context.Context, record slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, record.Clone())
	return nil
}

func (h *captureHandler) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h *captureHandler) WithGroup(string) slog.Handler { return h }

func (h *captureHandler) find(message string) (slog.Record, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, record := range h.records {
		if record.Message == message {
			return record, true
		}
	}
	return slog.Record{}, false
}

// TestSQLiteCreatesExpiresPartialIndex 钉住迁移层：带 TTL 的行必须有部分索引，
// 否则后台清理只能靠全表扫描找过期键。
func TestSQLiteCreatesExpiresPartialIndex(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "index.sqlite"))
	var name, sql string
	err := s.db.QueryRow(
		"SELECT name, sql FROM sqlite_master WHERE type='index' AND name='idx_yzgo_plugin_kv_expires'",
	).Scan(&name, &sql)
	if err != nil {
		t.Fatalf("expires index missing: %v", err)
	}
	if !strings.Contains(sql, "expires_at") || !strings.Contains(sql, "WHERE expires_at <> 0") {
		t.Fatalf("index sql = %q, want partial index on expires_at", sql)
	}
}

// TestPurgeExpiredDeletesInBatches 验证分批删除：超过单批上限的过期键必须被多轮
// 删净，永久键一行都不能少。
func TestPurgeExpiredDeletesInBatches(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "batch.sqlite"))
	kv := s.Scope("batch")

	// 先把存储时钟拨到两小时前写入 1 分钟 TTL：按真实时间这些键都已过期。
	past := time.Now().Add(-2 * time.Hour)
	s.setClock(func() time.Time { return past })
	const expired = cleanupBatchSize*2 + 137 // 1137 行，跨 3 批
	for i := 0; i < expired; i++ {
		if err := kv.Set(ctx, fmt.Sprintf("k%04d", i), []byte("v"), time.Minute); err != nil {
			t.Fatalf("set %d: %v", i, err)
		}
	}
	if err := kv.Set(ctx, "forever", []byte("v"), 0); err != nil {
		t.Fatal(err)
	}
	s.setClock(time.Now)

	removed, err := s.purgeExpired(ctx)
	if err != nil {
		t.Fatalf("purgeExpired: %v", err)
	}
	if removed != expired {
		t.Fatalf("removed = %d, want %d", removed, expired)
	}
	var rows int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM yzgo_plugin_kv").Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("rows after purge = %d, want 1（永久键必须保留）", rows)
	}
	if value, err := kv.Get(ctx, "forever"); err != nil || string(value) != "v" {
		t.Fatalf("永久键被清理: %q %v", value, err)
	}
}

// TestOpenWithOptionsCleanupFailureIsLogged 验证清理出错/超时不会被静默吞掉：
// 后台清理必须留下分类告警（只含固定类别，不得带 SQL 文本、表名、键或值），
// purgeExpired 也必须把 ctx 错误交还调用方。
func TestOpenWithOptionsCleanupFailureIsLogged(t *testing.T) {
	capture := &captureHandler{}
	path := filepath.Join(t.TempDir(), "cleanup.sqlite")
	s, err := OpenWithOptions(context.Background(), path, SQLiteOptions{
		Logger:          slog.New(capture),
		CleanupInterval: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
		removeTestTree(t, filepath.Dir(path))
	})

	// ctx 已结束：必须返回 ctx 错误，而不是 nil。
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.purgeExpired(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled purge = %v, want context.Canceled", err)
	}

	// 让后台清理必然失败：删表之后每 10ms 一轮的清理都会报错。
	if _, err := s.db.Exec("DROP TABLE yzgo_plugin_kv"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	var record slog.Record
	found := false
	for !found {
		if record, found = capture.find("plugin store cleanup failed"); found {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("后台清理失败被静默吞掉：没有 plugin store cleanup failed 告警")
		}
		time.Sleep(10 * time.Millisecond)
	}
	attrs := map[string]string{}
	record.Attrs(func(attr slog.Attr) bool {
		attrs[attr.Key] = attr.Value.String()
		return true
	})
	if attrs["error_class"] == "" {
		t.Fatalf("告警缺少 error_class: %v", attrs)
	}
	for key, value := range attrs {
		if strings.Contains(value, "yzgo_plugin_kv") || strings.Contains(value, "no such table") {
			t.Fatalf("告警泄漏了 SQL 细节: %s=%q", key, value)
		}
	}
}
