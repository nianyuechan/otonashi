package storage

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestNormalizeRedisTTL(t *testing.T) {
	cases := []struct {
		name string
		in   time.Duration
		want time.Duration
	}{
		{"zero", 0, 0},
		{"one nanosecond", time.Nanosecond, time.Millisecond},
		{"half millisecond", 500 * time.Microsecond, time.Millisecond},
		{"one millisecond", time.Millisecond, time.Millisecond},
		{"two seconds", 2 * time.Second, 2 * time.Second},
		{"negative", -time.Second, -time.Second},
	}
	for _, testCase := range cases {
		if got := normalizeRedisTTL(testCase.in); got != testCase.want {
			t.Fatalf("%s: normalizeRedisTTL(%v) = %v, want %v", testCase.name, testCase.in, got, testCase.want)
		}
	}
}

func assertNilContextKV(t *testing.T, backend Backend) {
	t.Helper()
	scope := backend.Scope("nilctx")
	if err := scope.Set(nil, "key", []byte("value"), 0); err != nil {
		t.Fatalf("Set(nil) = %v", err)
	}
	if got, err := scope.Get(nil, "key"); err != nil || string(got) != "value" {
		t.Fatalf("Get(nil) = %q, %v", got, err)
	}
	if won, err := scope.SetNX(nil, "nx", []byte("1"), 0); err != nil || !won {
		t.Fatalf("SetNX(nil) = %v, %v", won, err)
	}
	if swapped, err := scope.CompareAndSwap(nil, "nx", []byte("1"), []byte("2"), 0); err != nil || !swapped {
		t.Fatalf("CompareAndSwap(nil) = %v, %v", swapped, err)
	}
	if err := scope.Delete(nil, "key"); err != nil {
		t.Fatalf("Delete(nil) = %v", err)
	}
	if err := backend.Close(); err != nil {
		t.Fatalf("Close() = %v", err)
	}
	if _, err := scope.Get(nil, "nx"); !errors.Is(err, sdk.ErrStoreClosed) {
		t.Fatalf("closed Get(nil) = %v, want ErrStoreClosed", err)
	}
}

func TestStorageBackendsAcceptNilContext(t *testing.T) {
	t.Run("memory", func(t *testing.T) {
		assertNilContextKV(t, NewMemory())
	})
	t.Run("sqlite", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "nilctx.sqlite")
		t.Cleanup(func() { removeTestTree(t, filepath.Dir(path)) })
		store, err := Open(nil, path)
		if err != nil {
			t.Fatalf("Open(nil) = %v", err)
		}
		t.Cleanup(func() { _ = store.Close() })
		assertNilContextKV(t, store)
	})
	t.Run("redis", func(t *testing.T) {
		server := miniredis.RunT(t)
		store, err := OpenRedis(nil, RedisOptions{
			Addr: server.Addr(), MaxRetries: 0,
			DialTimeout: time.Second, ReadTimeout: time.Second, WriteTimeout: time.Second,
		})
		if err != nil {
			t.Fatalf("OpenRedis(nil) = %v", err)
		}
		t.Cleanup(func() { _ = store.Close() })
		assertNilContextKV(t, store)
	})
}

func TestRedisScopeSubMillisecondTTLIsRaised(t *testing.T) {
	backend, server := openTestRedis(t)
	scope := backend.Scope("ttl")
	subMillisecond := 500 * time.Microsecond
	if err := scope.Set(nil, "set", []byte("value"), subMillisecond); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if got := server.TTL("yzgo:ttl:v1:set"); got != time.Millisecond {
		t.Fatalf("Set TTL = %v, want 1ms", got)
	}
	if won, err := scope.SetNX(nil, "setnx", []byte("value"), subMillisecond); err != nil || !won {
		t.Fatalf("SetNX = %v, %v", won, err)
	}
	if got := server.TTL("yzgo:ttl:v1:setnx"); got != time.Millisecond {
		t.Fatalf("SetNX TTL = %v, want 1ms", got)
	}
	if swapped, err := scope.CompareAndSwap(nil, "cas", nil, []byte("value"), subMillisecond); err != nil || !swapped {
		t.Fatalf("CompareAndSwap = %v, %v", swapped, err)
	}
	if got := server.TTL("yzgo:ttl:v1:cas"); got != time.Millisecond {
		t.Fatalf("CompareAndSwap TTL = %v, want 1ms", got)
	}
}

func TestLegacyNilContextAndSubMillisecondTTL(t *testing.T) {
	backend, server := openTestRedis(t)
	legacy := backend.Legacy()
	if err := legacy.Set(nil, "legacy:subms", []byte("value"), 500*time.Microsecond); err != nil {
		t.Fatalf("Legacy.Set(nil) = %v", err)
	}
	if got := server.TTL("legacy:subms"); got != time.Millisecond {
		t.Fatalf("Legacy.Set TTL = %v, want 1ms", got)
	}
	if got, err := legacy.Get(nil, "legacy:subms"); err != nil || string(got) != "value" {
		t.Fatalf("Legacy.Get(nil) = %q, %v", got, err)
	}
	if _, err := legacy.TTL(nil, "legacy:subms"); err != nil {
		t.Fatalf("Legacy.TTL(nil) = %v", err)
	}
	if got, err := legacy.Incr(nil, "legacy:incr"); err != nil || got != 1 {
		t.Fatalf("Legacy.Incr(nil) = %d, %v", got, err)
	}
	if err := legacy.Delete(nil, "legacy:subms"); err != nil {
		t.Fatalf("Legacy.Delete(nil) = %v", err)
	}
	results, err := legacy.Batch(nil, LegacyOp{
		Kind: LegacySet, Key: "legacy:batch", Value: []byte("batch"), TTL: 500 * time.Microsecond,
	})
	if err != nil || len(results) != 1 || results[0].Err != nil {
		t.Fatalf("Legacy.Batch(nil) = %+v, %v", results, err)
	}
	if got := server.TTL("legacy:batch"); got != time.Millisecond {
		t.Fatalf("Legacy.Batch TTL = %v, want 1ms", got)
	}
	if _, err := legacy.Inspect(nil, "legacy:batch"); err != nil {
		t.Fatalf("Legacy.Inspect(nil) = %v", err)
	}
}

func TestSQLiteCloseCancelsActiveCleanup(t *testing.T) {
	capture := &captureHandler{}
	path := filepath.Join(t.TempDir(), "close-cleanup.sqlite")
	t.Cleanup(func() { removeTestTree(t, filepath.Dir(path)) })
	store, err := openSQLiteWithLogger(context.Background(), path, 5*time.Millisecond, slog.New(capture))
	if err != nil {
		t.Fatalf("openSQLiteWithLogger() = %v", err)
	}
	store.setClock(func() time.Time { return time.Unix(1000, 0) })
	scope := store.Scope("close")
	if err := scope.Set(context.Background(), "expired", []byte("value"), time.Second); err != nil {
		t.Fatalf("seed expired row: %v", err)
	}
	store.setClock(func() time.Time { return time.Unix(1010, 0) })

	// Hold a write lock from another connection so the background sweeper is
	// definitely blocked inside purgeExpired when Close is called.
	locker, err := sql.Open("sqlite", buildDSN(path))
	if err != nil {
		t.Fatalf("open locker: %v", err)
	}
	defer locker.Close()
	locker.SetMaxOpenConns(1)
	conn, err := locker.Conn(context.Background())
	if err != nil {
		t.Fatalf("locker connector: %v", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(context.Background(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatalf("acquire write lock: %v", err)
	}
	defer conn.ExecContext(context.Background(), "ROLLBACK")
	time.Sleep(100 * time.Millisecond)

	closeDone := make(chan error, 1)
	begin := time.Now()
	go func() { closeDone <- store.Close() }()
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Close() = %v", err)
		}
		if elapsed := time.Since(begin); elapsed > 2*time.Second {
			t.Fatalf("Close() took %v, want prompt cancellation", elapsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close() blocked while cleanup was waiting on the database lock")
	}
	if _, found := capture.find("plugin store cleanup failed"); found {
		t.Fatal("Close cancellation logged a cleanup failure warning")
	}
}
