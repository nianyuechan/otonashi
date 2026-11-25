package storage

import (
	"bytes"
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// Memory 是 internal/storage 提供的内存版 Backend，专供上层测试注入，避免
// 测试依赖真实 SQLite 文件或真实 Redis。它实现 Backend（Scope + Close），
// 错误分类、键合法性、TTL 与返回字节归属语义与 SQLite/Redis 后端对齐；数据
// 只存在于进程内存，Close 或进程结束后不保留，也不实现 WAL/pragma 等持久化
// 细节。
//
// 可达性：本包位于 internal/ 下，Otonashi 模块内的测试（internal/plugin、
// plugins/...）可以 import 本包并使用 NewMemory；模块外的消费者无法导入。若
// 将来需要给外部插件测试提供 fake，应把它下沉到 pkg/ 下的测试辅助包，并先经
// ADR 登记。
type Memory struct {
	mu     sync.Mutex
	data   map[string]map[string]memoryEntry
	now    func() time.Time
	closed atomic.Bool
}

var _ Backend = (*Memory)(nil)

type memoryEntry struct {
	value   []byte
	expires time.Time // 零值表示永久有效
}

// NewMemory 返回一个空的内存后端。
func NewMemory() *Memory {
	return &Memory{
		data: map[string]map[string]memoryEntry{},
		now:  time.Now,
	}
}

// Scope 按与 SQLite/Redis 相同的前缀规则绑定一个插件命名空间。
func (m *Memory) Scope(pluginID string) sdk.KVStore {
	return memoryScoped{backend: m, namespace: "yzgo:" + pluginID + ":v1"}
}

// Close 标记句柄关闭；此后所有操作返回 sdk.ErrStoreClosed。内存后端没有可
// 失败的资源清理，Close 恒返回 nil。
func (m *Memory) Close() error {
	m.closed.Store(true)
	return nil
}

type memoryScoped struct {
	backend   *Memory
	namespace string
}

func (v memoryScoped) validate(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if v.backend.closed.Load() {
		return sdk.ErrStoreClosed
	}
	if len(key) == 0 || len(key) > 1024 {
		return sdk.ErrInvalidKey
	}
	return nil
}

func (v memoryScoped) Get(ctx context.Context, key string) ([]byte, error) {
	if err := v.validate(ctx, key); err != nil {
		return nil, err
	}
	v.backend.mu.Lock()
	defer v.backend.mu.Unlock()
	ns := v.backend.data[v.namespace]
	entry, ok := ns[key]
	if !ok {
		return nil, sdk.ErrKeyNotFound
	}
	now := v.backend.now()
	if !entry.expires.IsZero() && !entry.expires.After(now) {
		// 与 SQLite 一致：读到过期键时惰性删除，不触碰并发写入的替换值。
		delete(ns, key)
		return nil, sdk.ErrKeyNotFound
	}
	return append([]byte(nil), entry.value...), nil
}

func (v memoryScoped) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	if err := v.validate(ctx, key); err != nil {
		return err
	}
	if ttl < 0 {
		return sdk.ErrInvalidTTL
	}
	if value == nil {
		value = []byte{}
	}
	var expires time.Time
	if ttl > 0 {
		expires = v.backend.now().Add(ttl)
	}
	stored := append([]byte(nil), value...)
	v.backend.mu.Lock()
	defer v.backend.mu.Unlock()
	ns := v.backend.data[v.namespace]
	if ns == nil {
		ns = map[string]memoryEntry{}
		v.backend.data[v.namespace] = ns
	}
	// 一次写入同时替换值与过期时间，保证覆盖写的 TTL 是原子替换。
	ns[key] = memoryEntry{value: stored, expires: expires}
	return nil
}

// SetNX 在同一把锁内完成"过期判定 + 写入"，与 SQLite/Redis 的跨进程语义
// 一致：过期条目视为不存在，零 TTL 表示永久有效。
func (v memoryScoped) SetNX(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	if err := v.validate(ctx, key); err != nil {
		return false, err
	}
	if ttl < 0 {
		return false, sdk.ErrInvalidTTL
	}
	if value == nil {
		value = []byte{}
	}
	stored := append([]byte(nil), value...)
	v.backend.mu.Lock()
	defer v.backend.mu.Unlock()
	ns := v.backend.data[v.namespace]
	if ns == nil {
		ns = map[string]memoryEntry{}
		v.backend.data[v.namespace] = ns
	}
	now := v.backend.now()
	if entry, ok := ns[key]; ok && (entry.expires.IsZero() || entry.expires.After(now)) {
		return false, nil
	}
	var expires time.Time
	if ttl > 0 {
		expires = now.Add(ttl)
	}
	ns[key] = memoryEntry{value: stored, expires: expires}
	return true, nil
}

// CompareAndSwap 在锁内比较当前字节并替换。expectedOld 为 nil 表示要求键
// 不存在（过期条目同样算不存在）；非 nil 时按字节完全相等比较。
func (v memoryScoped) CompareAndSwap(ctx context.Context, key string, expectedOld, newValue []byte, ttl time.Duration) (bool, error) {
	if err := v.validate(ctx, key); err != nil {
		return false, err
	}
	if ttl < 0 {
		return false, sdk.ErrInvalidTTL
	}
	if newValue == nil {
		newValue = []byte{}
	}
	stored := append([]byte(nil), newValue...)
	v.backend.mu.Lock()
	defer v.backend.mu.Unlock()
	ns := v.backend.data[v.namespace]
	if ns == nil {
		ns = map[string]memoryEntry{}
		v.backend.data[v.namespace] = ns
	}
	now := v.backend.now()
	entry, ok := ns[key]
	live := ok && (entry.expires.IsZero() || entry.expires.After(now))
	if expectedOld == nil {
		if live {
			return false, nil
		}
	} else {
		if !live || !bytes.Equal(entry.value, expectedOld) {
			return false, nil
		}
	}
	var expires time.Time
	if ttl > 0 {
		expires = now.Add(ttl)
	}
	ns[key] = memoryEntry{value: stored, expires: expires}
	return true, nil
}

func (v memoryScoped) Delete(ctx context.Context, key string) error {
	if err := v.validate(ctx, key); err != nil {
		return err
	}
	v.backend.mu.Lock()
	defer v.backend.mu.Unlock()
	if ns := v.backend.data[v.namespace]; ns != nil {
		delete(ns, key)
	}
	return nil
}
