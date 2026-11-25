package storage

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/redis/go-redis/v9"
)

// RedisOptions describes one explicitly selected Redis endpoint. The adapter
// never discovers or rewrites legacy keys automatically.
type RedisOptions struct {
	Addr         string
	Username     string
	Password     string
	DB           int
	MaxRetries   int
	DialTimeout  time.Duration
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
}

// Redis is a durable, plugin-scoped KV backend. go-redis reconnects between
// commands, while each command still observes its caller context. Values and
// operational errors are never returned as implicit empty data.
type Redis struct {
	client    *redis.Client
	closed    atomic.Bool
	closeOnce sync.Once
	closeErr  error
}

func OpenRedis(ctx context.Context, options RedisOptions) (*Redis, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(options.Addr) == "" || options.MaxRetries < 0 {
		return nil, sdk.ErrStoreUnavailable
	}
	client := redis.NewClient(&redis.Options{
		Addr:         options.Addr,
		Username:     options.Username,
		Password:     options.Password,
		DB:           options.DB,
		MaxRetries:   options.MaxRetries,
		DialTimeout:  options.DialTimeout,
		ReadTimeout:  options.ReadTimeout,
		WriteTimeout: options.WriteTimeout,
	})
	backend := &Redis{client: client}
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, sdk.ErrStoreUnavailable
	}
	return backend, nil
}

func (r *Redis) Scope(pluginID string) sdk.KVStore {
	return redisScoped{backend: r, prefix: "yzgo:" + pluginID + ":v1:"}
}

func (r *Redis) Close() error {
	r.closeOnce.Do(func() {
		r.closed.Store(true)
		if err := r.client.Close(); err != nil {
			r.closeErr = sdk.ErrStoreUnavailable
		}
	})
	return r.closeErr
}

type redisScoped struct {
	backend *Redis
	prefix  string
}

func (s redisScoped) validate(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.backend.closed.Load() {
		return sdk.ErrStoreClosed
	}
	if len(key) == 0 || len(key) > 1024 {
		return sdk.ErrInvalidKey
	}
	return nil
}

func (s redisScoped) failure(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if s.backend.closed.Load() {
		return sdk.ErrStoreClosed
	}
	// Redis errors can echo key names or connection details; keep the SDK
	// boundary stable and leave redacted logging to the caller.
	_ = err
	return sdk.ErrStoreUnavailable
}

func (s redisScoped) Get(ctx context.Context, key string) ([]byte, error) {
	if err := s.validate(ctx, key); err != nil {
		return nil, err
	}
	value, err := s.backend.client.Get(ctx, s.prefix+key).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, sdk.ErrKeyNotFound
	}
	if err != nil {
		return nil, s.failure(ctx, err)
	}
	return append([]byte(nil), value...), nil
}

func (s redisScoped) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	if err := s.validate(ctx, key); err != nil {
		return err
	}
	if ttl < 0 {
		return sdk.ErrInvalidTTL
	}
	if value == nil {
		value = []byte{}
	}
	if err := s.backend.client.Set(ctx, s.prefix+key, value, ttl).Err(); err != nil {
		return s.failure(ctx, err)
	}
	return nil
}

// SetNX maps to Redis SET ... NX with an optional PX expiry. The existence
// check and the write are one server-side command, so separate application
// instances cannot both observe "absent" and overwrite each other.
func (s redisScoped) SetNX(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	if err := s.validate(ctx, key); err != nil {
		return false, err
	}
	if ttl < 0 {
		return false, sdk.ErrInvalidTTL
	}
	if value == nil {
		value = []byte{}
	}
	stored, err := s.backend.client.SetNX(ctx, s.prefix+key, value, ttl).Result()
	if err != nil {
		return false, s.failure(ctx, err)
	}
	return stored, nil
}

// casScript compares and swaps one key atomically inside Redis. mode=absent
// requires a missing key; otherwise the current bytes must equal ARGV[1].
var casScript = redis.NewScript(`
local current = redis.call('GET', KEYS[1])
if ARGV[4] == 'absent' then
  if current then return 0 end
else
  if not current then return 0 end
  if current ~= ARGV[1] then return 0 end
end
if tonumber(ARGV[3]) > 0 then
  redis.call('SET', KEYS[1], ARGV[2], 'PX', ARGV[3])
else
  redis.call('SET', KEYS[1], ARGV[2])
end
return 1
`)

// CompareAndSwap runs the Lua script so the GET/compare/SET sequence cannot
// interleave with another process. A nil expectedOld is encoded as mode=absent
// because Redis cannot distinguish an absent key from an empty string by bytes
// alone. Sub-millisecond positive TTLs are raised to 1 ms so PX stays valid.
func (s redisScoped) CompareAndSwap(ctx context.Context, key string, expectedOld, newValue []byte, ttl time.Duration) (bool, error) {
	if err := s.validate(ctx, key); err != nil {
		return false, err
	}
	if ttl < 0 {
		return false, sdk.ErrInvalidTTL
	}
	mode := "value"
	expected := expectedOld
	if expectedOld == nil {
		mode = "absent"
		expected = []byte{}
	}
	if newValue == nil {
		newValue = []byte{}
	}
	ttlMS := ttl.Milliseconds()
	if ttl > 0 && ttlMS == 0 {
		ttlMS = 1
	}
	swapped, err := casScript.Run(ctx, s.backend.client, []string{s.prefix + key}, expected, newValue, ttlMS, mode).Int()
	if err != nil {
		return false, s.failure(ctx, err)
	}
	return swapped == 1, nil
}

func (s redisScoped) Delete(ctx context.Context, key string) error {
	if err := s.validate(ctx, key); err != nil {
		return err
	}
	if err := s.backend.client.Del(ctx, s.prefix+key).Err(); err != nil {
		return s.failure(ctx, err)
	}
	return nil
}
