// Package storage implements durable, plugin-scoped state in a separate SQLite
// database (plus a Redis adapter and a legacy Redis compatibility layer). It
// does not open or migrate legacy production databases.
//
// SQLite 后端按四个层次组织，每层职责与失败语义如下：
//
//   - 打开参数层（resolveOpenPath / prepareDatabaseFile / buildDSN）：路径
//     校验与绝对化、目录与数据库文件准备、DSN 与 pragma 决策。这一层不持有
//     连接；路径不合法返回普通校验错误（不是可用性故障，不应按后端错误重试），
//     目录/文件/DSN 层面的失败返回 sdk.ErrStoreUnavailable。
//   - 连接层（openConnection）：惰性打开 sqlite 驱动连接，并固定单连接池
//     （MaxOpenConns=1 / MaxIdleConns=1）。插件 KV 的写入模型是短事务、低
//     并发，多连接只会放大锁竞争。
//   - 迁移层（migrate）：创建插件 KV 表；失败时由 Open 关闭已打开的连接。
//     上下文已取消/超时原样返回 context 错误，其余迁移失败返回
//     sdk.ErrStoreUnavailable。
//   - 作用域读写层（scoped）：绑定插件命名空间，先做上下文/句柄关闭/键合法性
//     校验，再执行 Get/Set/SetNX/CompareAndSwap/Delete；错误分类见 sdk 哨兵
//     错误与 ADR 0003。
//
// pragma 决策：默认 WAL + synchronous(NORMAL) + busy_timeout(5000)。WAL 把随机
// 写变成顺序追加，NORMAL 只在 checkpoint 时刷盘，避免每次提交都全盘 fsync；
// busy_timeout 吸收启动时 journal_mode(WAL) 需要短暂独占锁、以及后台清理协程
// 与前台写入的短暂争用。进程崩溃或断电时可能丢失最后若干未 checkpoint 的事务，
// 这是本机 200 msg/s 目标下用持久性换吞吐的明确取舍。
package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	_ "modernc.org/sqlite"
)

type SQLite struct {
	db   *sql.DB
	path string
	// now is guarded by clockMu because the background sweeper reads it while
	// tests advance the clock to exercise TTL expiry deterministically.
	clockMu sync.RWMutex
	now     func() time.Time

	closed    atomic.Bool
	closeOnce sync.Once
	closeErr  error

	// logger 只接收错误分类与耗时，绝不接收 SQL 参数、键或状态值；nil 时不产生
	// 任何日志，行为与引入前完全一致。
	logger *slog.Logger

	cleanupInterval time.Duration
	stopCleanup     chan struct{}
	cleanupDone     chan struct{}
	cleanupCancel   context.CancelFunc
}

const (
	// defaultCleanupInterval 是后台过期键清理的周期。它比 TTL 粒度粗得多，
	// 只负责把永久不再读取的过期行从磁盘上回收；读取路径仍保留惰性删除。
	defaultCleanupInterval = time.Minute
	// cleanupTimeout 限制单轮清理的持锁时间，避免大表删除阻塞前台写入。
	cleanupTimeout = 15 * time.Second
	// cleanupBatchSize 把一轮清理切成多个短事务：每批最多删除这么多行，单条
	// DELETE 的持锁时间与回滚代价都有上界，ctx 到期也不会让整轮白忙活。
	cleanupBatchSize = 500
	// cleanupSlowThreshold 是单轮清理的慢耗时告警线，只用于可观测性。
	cleanupSlowThreshold = 500 * time.Millisecond
)

// SQLiteOptions 是 Open 的可选参数；零值等价于 Open 的历史默认行为。
type SQLiteOptions struct {
	// Logger 接收清理失败/慢耗时与存储操作失败的分类告警；nil 时不写日志。
	Logger *slog.Logger
	// CleanupInterval 覆盖后台过期键清理周期；<=0 时使用
	// defaultCleanupInterval。
	CleanupInterval time.Duration
}

// Open 按四层顺序打开 SQLite 后端：参数与文件准备 → 连接 → 迁移 → 返回可
// 绑定命名空间的句柄。任何一步失败都会清理已取得的资源，错误分类与重构前
// 保持一致。
func Open(ctx context.Context, path string) (*SQLite, error) {
	return OpenWithOptions(ctx, path, SQLiteOptions{})
}

// OpenWithOptions 与 Open 语义一致，额外接受可选的日志器与清理周期。
func OpenWithOptions(ctx context.Context, path string, opts SQLiteOptions) (*SQLite, error) {
	interval := opts.CleanupInterval
	if interval <= 0 {
		interval = defaultCleanupInterval
	}
	return openSQLiteWithLogger(ctx, path, interval, opts.Logger)
}

// openSQLite 保留测试直接驱动清理周期的入口：非正周期不启动后台清理。
func openSQLite(ctx context.Context, path string, cleanupInterval time.Duration) (*SQLite, error) {
	return openSQLiteWithLogger(ctx, path, cleanupInterval, nil)
}

func openSQLiteWithLogger(ctx context.Context, path string, cleanupInterval time.Duration, logger *slog.Logger) (*SQLite, error) {
	ctx = normalizeContext(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	abs, err := resolveOpenPath(path)
	if err != nil {
		return nil, err
	}
	if err := prepareDatabaseFile(abs); err != nil {
		return nil, err
	}
	db, err := openConnection(buildDSN(abs))
	if err != nil {
		return nil, err
	}
	s := &SQLite{db: db, path: abs, now: time.Now, cleanupInterval: cleanupInterval, logger: logger}
	if err := migrate(ctx, db); err != nil {
		_ = s.Close()
		return nil, err
	}
	s.startCleanup()
	return s, nil
}

// resolveOpenPath 属于打开参数层：校验路径并解析为绝对路径。
// 失败语义：空白/空串或 ":memory:" 返回普通校验错误；无法解析绝对路径返回
// sdk.ErrStoreUnavailable。
func resolveOpenPath(path string) (string, error) {
	if strings.TrimSpace(path) == "" || path == ":memory:" {
		return "", fmt.Errorf("plugin store requires a persistent file path")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", sdk.ErrStoreUnavailable
	}
	return abs, nil
}

// prepareDatabaseFile 属于打开参数层：确保父目录存在，并创建（不截断）数据
// 库文件。目录或文件创建失败返回 sdk.ErrStoreUnavailable。
func prepareDatabaseFile(abs string) error {
	if err := os.MkdirAll(filepath.Dir(abs), 0700); err != nil {
		return sdk.ErrStoreUnavailable
	}
	file, err := os.OpenFile(abs, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return sdk.ErrStoreUnavailable
	}
	if err := file.Close(); err != nil {
		return sdk.ErrStoreUnavailable
	}
	return nil
}

// buildDSN 属于打开参数层：把绝对路径拼成 file URI，并挂上默认 pragma 组合。
// 本函数不做 IO；pragma 只在这里决策，连接层与作用域层不得再改写日志模式。
func buildDSN(abs string) string {
	uriPath := filepath.ToSlash(abs)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath // Windows drive paths need file:///G:/...
	}
	dsn := url.URL{Scheme: "file", Path: uriPath}
	dsn.RawQuery = defaultPragmas().Encode()
	return dsn.String()
}

// openConnection 属于连接层：惰性打开驱动连接并应用单连接池设置。sql.Open
// 本身不发起 IO，真正的连通性在迁移语句上体现；打开失败返回
// sdk.ErrStoreUnavailable。
func openConnection(dsn string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, sdk.ErrStoreUnavailable
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return db, nil
}

// migrate 属于迁移层：创建插件 KV 表与过期键部分索引。失败时不在这里关连接，
// 由 Open 统一清理；上下文已取消/超时原样返回 context 错误，其余失败返回
// sdk.ErrStoreUnavailable。
func migrate(ctx context.Context, db *sql.DB) error {
	// The DSN already selects WAL; this statement runs once per process and
	// only creates the table, so no journal-mode switch is needed here.
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS yzgo_plugin_kv (
		namespace TEXT NOT NULL,
		key TEXT NOT NULL,
		value BLOB NOT NULL,
		expires_at INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (namespace, key)
	) WITHOUT ROWID`)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return sdk.ErrStoreUnavailable
	}
	// 过期键清理按 expires_at 过滤并排序。部分索引只覆盖带 TTL 的行：永久键不占
	// 索引空间，后台清理也不必再全表扫描。IF NOT EXISTS 让已存在的库幂等升级。
	if _, err := db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_yzgo_plugin_kv_expires ON yzgo_plugin_kv(expires_at) WHERE expires_at <> 0`); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return sdk.ErrStoreUnavailable
	}
	return nil
}

// defaultPragmas 返回连接 DSN 的 pragma 组合。WAL 把提交变成对 -wal 文件的
// 顺序追加，synchronous(NORMAL) 只在 checkpoint 时刷盘，实测把默认后端从
// FULL + 回滚日志的 ~9 提交/秒提升到万级；代价是进程崩溃或断电可能丢失最后
// 若干未 checkpoint 的事务。busy_timeout(5000) 覆盖 WAL 启动的短暂独占锁以及
// 后台清理与前台写入的争用。
func defaultPragmas() url.Values {
	query := url.Values{}
	query.Add("_pragma", "busy_timeout(5000)")
	query.Add("_pragma", "journal_mode(WAL)")
	query.Add("_pragma", "synchronous(NORMAL)")
	// wal_autocheckpoint(256) 把自动检查点阈值降到约 1 MiB：WAL 不再攒到数 MiB
	// 才一次性回写主库，检查点造成的停顿随之变短。journal_size_limit(8388608)
	// 给检查点后的 WAL 留 8 MiB 上限，避免文件只增不减。两者都必须在
	// journal_mode(WAL) 之后生效，DSN 中同名参数按添加顺序执行。
	query.Add("_pragma", "wal_autocheckpoint(256)")
	query.Add("_pragma", "journal_size_limit(8388608)")
	return query
}

// Scope binds a namespace using a separate SQL column and bound parameters;
// neither punctuation in a key nor in an id can escape into another plugin.
func (s *SQLite) Scope(pluginID string) sdk.KVStore {
	return scoped{s: s, namespace: "yzgo:" + pluginID + ":v1"}
}

// Path 返回打开时解析出的绝对数据库路径。
func (s *SQLite) Path() string { return s.path }

func (s *SQLite) Close() error {
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		// Stop the sweeper before closing the pool: it must not race a query
		// against a closing *sql.DB, and Close must not return while it runs.
		// Cancel an in-flight purge first so Close does not wait for a full
		// cleanup batch (or busy_timeout) to finish.
		if s.stopCleanup != nil {
			if s.cleanupCancel != nil {
				s.cleanupCancel()
			}
			close(s.stopCleanup)
			<-s.cleanupDone
		}
		if err := s.db.Close(); err != nil {
			s.closeErr = sdk.ErrStoreUnavailable
		}
	})
	return s.closeErr
}

// clockNow reads the injectable clock under the lock shared with setClock, so
// the sweeper and a test that advances time never touch the func value
// concurrently.
func (s *SQLite) clockNow() time.Time {
	s.clockMu.RLock()
	now := s.now
	s.clockMu.RUnlock()
	return now()
}

func (s *SQLite) setClock(now func() time.Time) {
	s.clockMu.Lock()
	s.now = now
	s.clockMu.Unlock()
}

// startCleanup launches the periodic expired-key sweeper. It is a no-op for a
// non-positive interval, which tests use when they drive purgeExpired directly.
func (s *SQLite) startCleanup() {
	if s.cleanupInterval <= 0 {
		return
	}
	s.stopCleanup = make(chan struct{})
	s.cleanupDone = make(chan struct{})
	cleanupCtx, cleanupCancel := context.WithCancel(context.Background())
	s.cleanupCancel = cleanupCancel
	go func() {
		defer close(s.cleanupDone)
		defer cleanupCancel()
		ticker := time.NewTicker(s.cleanupInterval)
		defer ticker.Stop()
		for {
			select {
			case <-s.stopCleanup:
				return
			case <-ticker.C:
				started := time.Now()
				ctx, cancel := context.WithTimeout(cleanupCtx, cleanupTimeout)
				removed, err := s.purgeExpired(ctx)
				cancel()
				elapsed := time.Since(started)
				switch {
				case err != nil:
					if s.closed.Load() && errors.Is(err, context.Canceled) {
						continue
					}
					// 只记录错误分类与耗时：错误原文可能带 SQL 细节，键与状态值
					// 更不允许进日志。
					s.warn("plugin store cleanup failed",
						"error_class", classifyStoreError(err),
						"elapsed_ms", elapsed.Milliseconds())
				case elapsed >= cleanupSlowThreshold:
					s.warn("plugin store cleanup slow",
						"elapsed_ms", elapsed.Milliseconds(),
						"removed", removed)
				}
			}
		}
	}()
}

// purgeExpired deletes every row whose TTL elapsed at the store clock and
// returns the number removed. It never deletes a zero-expiry row, so a
// concurrent Set that replaced the TTL with "forever" is untouched.
//
// 删除按 cleanupBatchSize 分批进行：每批一个短事务，循环到某批不足一批或 ctx
// 结束为止。ctx 到期时已提交的批次保留，返回已删除行数与 ctx 错误，调用方据此
// 告警，不会出现"整轮回滚、什么都没清掉"的结果。子查询显式列出主键列，兼容
// WITHOUT ROWID 表；ORDER BY expires_at 让 expires_at 部分索引直接提供待删行。
func (s *SQLite) purgeExpired(ctx context.Context) (int64, error) {
	var removed int64
	for {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		result, err := s.db.ExecContext(ctx,
			`DELETE FROM yzgo_plugin_kv WHERE (namespace, key) IN (
				SELECT namespace, key FROM yzgo_plugin_kv
				WHERE expires_at <> 0 AND expires_at <= ?
				ORDER BY expires_at LIMIT ?)`,
			s.clockNow().UnixMilli(), cleanupBatchSize)
		if err != nil {
			return removed, err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return removed, err
		}
		removed += affected
		if affected < cleanupBatchSize {
			return removed, nil
		}
	}
}

// expiryMillis converts a non-negative TTL to the stored millisecond deadline.
// Zero means "never expires"; sub-millisecond TTLs round up so a positive TTL
// never expires at the instant it is written.
func expiryMillis(now time.Time, ttl time.Duration) int64 {
	if ttl <= 0 {
		return 0
	}
	until := now.Add(ttl)
	millis := until.UnixMilli()
	if until.Nanosecond()%int(time.Millisecond) != 0 {
		millis++
	}
	return millis
}

type scoped struct {
	s         *SQLite
	namespace string
}

func (v scoped) validate(ctx context.Context, key string) (context.Context, error) {
	return validateKeyOp(ctx, v.s.closed.Load(), key)
}

func (v scoped) failure(ctx context.Context, cause error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if v.s.closed.Load() {
		return sdk.ErrStoreClosed
	}
	// Avoid logging SQL error payloads, which may contain state values: only the
	// fixed error class reaches the log, the caller still gets the sentinel.
	v.s.warn("plugin store operation failed", "error_class", classifyStoreError(cause))
	return sdk.ErrStoreUnavailable
}

// warn 是 nil 安全的日志出口：未注入 logger 时不产生任何输出。
func (s *SQLite) warn(msg string, args ...any) {
	if s == nil || s.logger == nil {
		return
	}
	s.logger.Warn(msg, args...)
}

// classifyStoreError 把底层错误映射成固定类别（busy / locked / corrupt / io /
// timeout / other）。返回值是常量字符串，绝不包含 SQL 文本、绑定参数、键或状态
// 值，因此可以安全写进日志。
func classifyStoreError(err error) string {
	if err == nil {
		return "other"
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "timeout"
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "busy"):
		return "busy"
	case strings.Contains(msg, "locked"):
		return "locked"
	case strings.Contains(msg, "corrupt"), strings.Contains(msg, "malformed"), strings.Contains(msg, "not a database"):
		return "corrupt"
	case strings.Contains(msg, "i/o"), strings.Contains(msg, "ioerr"), strings.Contains(msg, "disk"),
		strings.Contains(msg, "readonly"), strings.Contains(msg, "read-only"):
		return "io"
	case strings.Contains(msg, "timeout"), strings.Contains(msg, "deadline"):
		return "timeout"
	default:
		return "other"
	}
}

func (v scoped) Get(ctx context.Context, key string) ([]byte, error) {
	ctx, err := v.validate(ctx, key)
	if err != nil {
		return nil, err
	}
	var value []byte
	var expires int64
	err = v.s.db.QueryRowContext(ctx, "SELECT value, expires_at FROM yzgo_plugin_kv WHERE namespace=? AND key=?", v.namespace, key).Scan(&value, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, sdk.ErrKeyNotFound
	}
	if err != nil {
		return nil, v.failure(ctx, err)
	}
	now := v.s.clockNow().UnixMilli()
	if expires != 0 && expires <= now {
		// Do not delete a concurrent replacement with a later expiry or no TTL.
		_, err = v.s.db.ExecContext(ctx, "DELETE FROM yzgo_plugin_kv WHERE namespace=? AND key=? AND expires_at<>0 AND expires_at<=?", v.namespace, key, now)
		if err != nil {
			return nil, v.failure(ctx, err)
		}
		return nil, sdk.ErrKeyNotFound
	}
	return append([]byte{}, value...), nil
}

func (v scoped) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	ctx, err := v.validate(ctx, key)
	if err != nil {
		return err
	}
	if ttl < 0 {
		return sdk.ErrInvalidTTL
	}
	if value == nil {
		value = []byte{}
	}
	expires := expiryMillis(v.s.clockNow(), ttl)
	_, err = v.s.db.ExecContext(ctx, `INSERT INTO yzgo_plugin_kv(namespace,key,value,expires_at) VALUES(?,?,?,?)
		ON CONFLICT(namespace,key) DO UPDATE SET value=excluded.value,expires_at=excluded.expires_at`, v.namespace, key, value, expires)
	if err != nil {
		return v.failure(ctx, err)
	}
	return nil
}

// SetNX stores only when the key is absent or its previous TTL already elapsed.
// The conditional upsert is a single statement, so it is atomic both within one
// process and across processes sharing the same SQLite file.
func (v scoped) SetNX(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	ctx, err := v.validate(ctx, key)
	if err != nil {
		return false, err
	}
	if ttl < 0 {
		return false, sdk.ErrInvalidTTL
	}
	if value == nil {
		value = []byte{}
	}
	nowTime := v.s.clockNow()
	expires := expiryMillis(nowTime, ttl)
	now := nowTime.UnixMilli()
	result, err := v.s.db.ExecContext(ctx, `INSERT INTO yzgo_plugin_kv(namespace,key,value,expires_at) VALUES(?,?,?,?)
		ON CONFLICT(namespace,key) DO UPDATE SET value=excluded.value,expires_at=excluded.expires_at
		WHERE yzgo_plugin_kv.expires_at<>0 AND yzgo_plugin_kv.expires_at<=?`,
		v.namespace, key, value, expires, now)
	if err != nil {
		return false, v.failure(ctx, err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, v.failure(ctx, err)
	}
	return rows > 0, nil
}

// CompareAndSwap performs the conditional update in one statement. A nil
// expectedOld requires the key to be absent (an expired row counts as absent);
// a non-nil expectedOld must match the stored bytes exactly and the row must
// still be live. RowsAffected distinguishes a swap from a lost race.
func (v scoped) CompareAndSwap(ctx context.Context, key string, expectedOld, newValue []byte, ttl time.Duration) (bool, error) {
	ctx, err := v.validate(ctx, key)
	if err != nil {
		return false, err
	}
	if ttl < 0 {
		return false, sdk.ErrInvalidTTL
	}
	if newValue == nil {
		newValue = []byte{}
	}
	nowTime := v.s.clockNow()
	expires := expiryMillis(nowTime, ttl)
	now := nowTime.UnixMilli()

	var result sql.Result
	if expectedOld == nil {
		result, err = v.s.db.ExecContext(ctx, `INSERT INTO yzgo_plugin_kv(namespace,key,value,expires_at) VALUES(?,?,?,?)
			ON CONFLICT(namespace,key) DO UPDATE SET value=excluded.value,expires_at=excluded.expires_at
			WHERE yzgo_plugin_kv.expires_at<>0 AND yzgo_plugin_kv.expires_at<=?`,
			v.namespace, key, newValue, expires, now)
	} else {
		result, err = v.s.db.ExecContext(ctx, `UPDATE yzgo_plugin_kv SET value=?,expires_at=?
			WHERE namespace=? AND key=? AND value=? AND (expires_at=0 OR expires_at>?)`,
			newValue, expires, v.namespace, key, expectedOld, now)
	}
	if err != nil {
		return false, v.failure(ctx, err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, v.failure(ctx, err)
	}
	return rows > 0, nil
}

func (v scoped) Delete(ctx context.Context, key string) error {
	ctx, err := v.validate(ctx, key)
	if err != nil {
		return err
	}
	_, err = v.s.db.ExecContext(ctx, "DELETE FROM yzgo_plugin_kv WHERE namespace=? AND key=?", v.namespace, key)
	if err != nil {
		return v.failure(ctx, err)
	}
	return nil
}
