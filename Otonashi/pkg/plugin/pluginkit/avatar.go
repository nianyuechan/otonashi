package pluginkit

// avatar.go provides one shared QQ avatar path for every card plugin. The
// original HTTP client is process-wide, concurrent misses for one user share a
// single download, and the resulting 128 px JPEG data URI is cached in the
// plugin-scoped KV store for 24 hours. A failed lookup returns an empty string
// and an error; callers keep their first-character gradient placeholder.

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "golang.org/x/image/webp"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// QQAvatarPrimarySize and QQAvatarFallbackSize mirror qlogo's two common
	// avatar sizes. The smaller request is only used after the primary fails.
	QQAvatarPrimarySize  = 640
	QQAvatarFallbackSize = 100
	// QQAvatarOutputSize keeps the embedded avatar at 128 px, the exact box used
	// by the check-in card after its 58 px frame and high-DPI rounding.
	QQAvatarOutputSize = 128
	// QQAvatarCacheTTL keeps a stable avatar warm for a full day.
	QQAvatarCacheTTL = 24 * time.Hour
	// qqAvatarMaxInputBytes bounds one qlogo response before decoding.
	qqAvatarMaxInputBytes = 2 << 20
	// qqAvatarMaxOutputBytes bounds one data URI; a normal 128 px JPEG is far
	// smaller, so a larger response is treated as a broken source.
	qqAvatarMaxOutputBytes = 64 << 10
	// qqAvatarMaxMemoryEntries bounds the in-process hot cache. Each value is
	// only a few KiB, but an unbounded map over a long-lived process is still a
	// leak.
	qqAvatarMaxMemoryEntries = 512
	// GroupAvatarCachePrefix keeps group pictures in their own KV namespace.
	GroupAvatarCachePrefix = "avatar:group:v1:"
	// qqAvatarDefaultTimeout bounds one qlogo request including the body.
	qqAvatarDefaultTimeout = 5 * time.Second
)

var (
	errQQAvatarInvalidUser = errors.New("pluginkit.avatar: user id must be positive")
	errQQAvatarUnavailable = errors.New("pluginkit.avatar: unavailable")
	errQQAvatarTooLarge    = errors.New("pluginkit.avatar: response too large")

	// defaultQQAvatarFetcher has no KV store, so its free-function form still
	// coalesces and hot-caches in memory. Plugin callers should use
	// FetchQQAvatarDataURIWithStore to persist the 24-hour cache.
	defaultQQAvatarFetcher    = NewAvatarFetcher(nil)
	groupAvatarDefaultFetcher = NewGroupAvatarFetcher(nil)
	qqAvatarMemory            = newAvatarMemoryCache(qqAvatarMaxMemoryEntries, QQAvatarCacheTTL)
	qqAvatarFlights           flightGroup
)

// QQAvatarEndpoint builds the qlogo URL for one user and size. It is exposed on
// AvatarFetcher so tests can point at a local server without changing the
// production host.
type QQAvatarEndpoint func(userID int64, size int) string

// AvatarFetcher downloads and encodes one QQ avatar. Store and Client are
// optional; nil uses the plugin-scoped cache supplied by the caller and the
// process-wide pooled HTTP client. All fields are safe to read concurrently
// after construction, but must not be mutated while Fetch is running.
type AvatarFetcher struct {
	Store    sdk.KVStore
	Client   *http.Client
	Endpoint QQAvatarEndpoint
	TTL      time.Duration
	Timeout  time.Duration
	// KeyPrefix separates cache namespaces. The zero value keeps the historical
	// "avatar:qq:v1:" user key; a group fetcher must use another prefix, or a
	// group id equal to a user id would overwrite that user's cached avatar.
	KeyPrefix string
}

// NewAvatarFetcher creates a fetcher. A nil store keeps the hot in-memory cache
// but skips persistence; the free function form uses that mode.
func NewAvatarFetcher(store sdk.KVStore) *AvatarFetcher {
	return &AvatarFetcher{Store: store}
}

// FetchQQAvatarDataURI returns a 128 px JPEG data URI for one QQ user. It is the
// no-store convenience form; concurrent calls share one download and a 24-hour
// in-memory cache. userID <= 0, a network error, or an invalid image returns an
// empty string and an error.
func FetchQQAvatarDataURI(ctx context.Context, userID int64) (string, error) {
	return defaultQQAvatarFetcher.Fetch(ctx, userID)
}

// FetchQQAvatarDataURIWithStore is the plugin path: the same result is
// persisted under a plugin-scoped KV key for 24 hours. A cache outage is
// non-fatal; the freshly fetched avatar is still returned.
func FetchQQAvatarDataURIWithStore(ctx context.Context, store sdk.KVStore, userID int64) (string, error) {
	return NewAvatarFetcher(store).Fetch(ctx, userID)
}

// GroupAvatarEndpoint builds the qlogo URL for one group and size. The group
// picture service takes the id twice, so a fetcher cannot reuse the user form.
func GroupAvatarEndpoint(groupID int64, size int) string {
	return fmt.Sprintf("https://p.qlogo.cn/gh/%d/%d/%d", groupID, groupID, size)
}

// NewGroupAvatarFetcher creates a group-picture fetcher that persists under its
// own key prefix, so the same numeric id never collides with a user avatar.
func NewGroupAvatarFetcher(store sdk.KVStore) *AvatarFetcher {
	return &AvatarFetcher{Store: store, Endpoint: GroupAvatarEndpoint, KeyPrefix: GroupAvatarCachePrefix}
}

// FetchGroupAvatarDataURI returns a 128 px JPEG data URI for one QQ group using
// the process-wide hot cache and singleflight, without persistence.
func FetchGroupAvatarDataURI(ctx context.Context, groupID int64) (string, error) {
	return groupAvatarDefaultFetcher.Fetch(ctx, groupID)
}

// FetchGroupAvatarDataURIWithStore is the plugin path: the same result is
// persisted in the plugin-scoped KV store for 24 hours under the group prefix.
func FetchGroupAvatarDataURIWithStore(ctx context.Context, store sdk.KVStore, groupID int64) (string, error) {
	return NewGroupAvatarFetcher(store).Fetch(ctx, groupID)
}

// Fetch resolves one avatar. Negative or zero ids never reach the network.
func (f *AvatarFetcher) Fetch(ctx context.Context, userID int64) (string, error) {
	if userID <= 0 {
		return "", errQQAvatarInvalidUser
	}
	if ctx == nil {
		ctx = context.Background()
	}
	endpoint := f.endpoint()
	key := f.cacheKeyFor(userID)
	cacheKey := endpoint(userID, QQAvatarPrimarySize) + "|" + key
	if cached, ok := qqAvatarMemory.get(cacheKey, time.Now()); ok {
		return cached, nil
	}
	if cached, ok := f.storeGet(ctx, key); ok {
		qqAvatarMemory.put(cacheKey, cached, time.Now().Add(f.ttl()))
		return cached, nil
	}

	data, err := qqAvatarFlights.Do(ctx, cacheKey, func(flightCtx context.Context) ([]byte, error) {
		if cached, ok := qqAvatarMemory.get(cacheKey, time.Now()); ok {
			return []byte(cached), nil
		}
		if cached, ok := f.storeGet(flightCtx, key); ok {
			return []byte(cached), nil
		}
		uri, err := f.download(flightCtx, endpoint, userID)
		if err != nil {
			return nil, err
		}
		qqAvatarMemory.put(cacheKey, uri, time.Now().Add(f.ttl()))
		f.storePut(flightCtx, key, uri)
		return []byte(uri), nil
	})
	if err != nil {
		return "", err
	}
	uri := string(data)
	if !validQQAvatarDataURI(uri) {
		return "", errQQAvatarUnavailable
	}
	return uri, nil
}

// cacheKeyFor keeps one namespace per avatar kind. A zero KeyPrefix preserves
// the historical user key so existing caches keep working.
func (f *AvatarFetcher) cacheKeyFor(id int64) string {
	if f != nil && f.KeyPrefix != "" {
		return f.KeyPrefix + strconv.FormatInt(id, 10)
	}
	return qqAvatarCacheKey(id)
}

func (f *AvatarFetcher) endpoint() QQAvatarEndpoint {
	if f != nil && f.Endpoint != nil {
		return f.Endpoint
	}
	return func(userID int64, size int) string {
		return fmt.Sprintf("https://q1.qlogo.cn/g?b=qq&nk=%d&s=%d", userID, size)
	}
}

func (f *AvatarFetcher) ttl() time.Duration {
	if f != nil && f.TTL > 0 {
		return f.TTL
	}
	return QQAvatarCacheTTL
}

func (f *AvatarFetcher) timeout() time.Duration {
	if f != nil && f.Timeout > 0 {
		return f.Timeout
	}
	return qqAvatarDefaultTimeout
}

func (f *AvatarFetcher) client() *http.Client {
	if f != nil && f.Client != nil {
		return f.Client
	}
	return HTTPClient()
}

func (f *AvatarFetcher) download(ctx context.Context, endpoint QQAvatarEndpoint, userID int64) (string, error) {
	var lastErr error
	for _, size := range []int{QQAvatarPrimarySize, QQAvatarFallbackSize} {
		requestCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), f.timeout())
		uri, err := f.downloadSize(requestCtx, endpoint, userID, size)
		ctxErr := requestCtx.Err()
		cancel()
		if err == nil {
			return uri, nil
		}
		lastErr = err
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			return "", ctxErr
		}
	}
	if lastErr == nil {
		lastErr = errQQAvatarUnavailable
	}
	return "", lastErr
}

func (f *AvatarFetcher) downloadSize(ctx context.Context, endpoint QQAvatarEndpoint, userID int64, size int) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint(userID, size), nil)
	if err != nil {
		return "", errors.New("pluginkit.avatar: build request")
	}
	request.Header.Set("Accept", "image/jpeg,image/png,image/webp")
	request.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Otonashi/1.0")
	response, err := f.client().Do(request)
	if err != nil {
		return "", errQQAvatarUnavailable
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: http status %d", errQQAvatarUnavailable, response.StatusCode)
	}
	if response.ContentLength > qqAvatarMaxInputBytes {
		return "", errQQAvatarTooLarge
	}
	payload, err := io.ReadAll(io.LimitReader(response.Body, qqAvatarMaxInputBytes+1))
	if err != nil {
		return "", errQQAvatarUnavailable
	}
	if len(payload) == 0 || len(payload) > qqAvatarMaxInputBytes {
		return "", errQQAvatarTooLarge
	}
	return qqAvatarDataURI(payload)
}

func qqAvatarDataURI(payload []byte) (string, error) {
	config, _, err := image.DecodeConfig(bytes.NewReader(payload))
	if err != nil || config.Width <= 0 || config.Height <= 0 {
		return "", errQQAvatarUnavailable
	}
	source, _, err := image.Decode(bytes.NewReader(payload))
	if err != nil {
		return "", errQQAvatarUnavailable
	}
	encoded, err := encodeJPEGWithin(scaleCenterSquare(source, QQAvatarOutputSize), qqAvatarMaxOutputBytes)
	if err != nil {
		return "", errQQAvatarUnavailable
	}
	uri := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(encoded)
	if !validQQAvatarDataURI(uri) {
		return "", errQQAvatarUnavailable
	}
	return uri, nil
}

func qqAvatarCacheKey(userID int64) string {
	return "avatar:qq:v1:" + strconv.FormatInt(userID, 10)
}

func validQQAvatarDataURI(uri string) bool {
	const prefix = "data:image/jpeg;base64,"
	if !strings.HasPrefix(uri, prefix) || len(uri) > qqAvatarMaxOutputBytes*2 {
		return false
	}
	payload, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(uri, prefix))
	if err != nil || len(payload) == 0 || len(payload) > qqAvatarMaxOutputBytes {
		return false
	}
	if len(payload) < 2 || payload[0] != 0xff || payload[1] != 0xd8 {
		return false
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(payload))
	return err == nil && config.Width > 0 && config.Height > 0
}

func (f *AvatarFetcher) storeGet(ctx context.Context, key string) (string, bool) {
	if f == nil || f.Store == nil {
		return "", false
	}
	raw, err := f.Store.Get(ctx, key)
	if err != nil {
		return "", false
	}
	uri := string(raw)
	if !validQQAvatarDataURI(uri) {
		return "", false
	}
	return uri, true
}

func (f *AvatarFetcher) storePut(ctx context.Context, key, uri string) {
	if f == nil || f.Store == nil || !validQQAvatarDataURI(uri) {
		return
	}
	// Cache writes are best effort: a read-only or briefly unavailable store
	// must not discard an otherwise valid avatar.
	_ = f.Store.Set(ctx, key, []byte(uri), f.ttl())
}

type avatarMemoryEntry struct {
	uri     string
	expires time.Time
}

type avatarMemoryCache struct {
	mu      sync.Mutex
	entries map[string]avatarMemoryEntry
	max     int
	ttl     time.Duration
}

func newAvatarMemoryCache(maxEntries int, ttl time.Duration) *avatarMemoryCache {
	if maxEntries <= 0 {
		maxEntries = qqAvatarMaxMemoryEntries
	}
	return &avatarMemoryCache{entries: map[string]avatarMemoryEntry{}, max: maxEntries, ttl: ttl}
}

func (c *avatarMemoryCache) get(key string, now time.Time) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return "", false
	}
	if !now.Before(entry.expires) {
		delete(c.entries, key)
		return "", false
	}
	return entry.uri, true
}

func (c *avatarMemoryCache) put(key, uri string, expires time.Time) {
	if key == "" || !validQQAvatarDataURI(uri) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[key] = avatarMemoryEntry{uri: uri, expires: expires}
	c.prune(expires.Add(-c.ttl))
	for len(c.entries) > c.max {
		c.evictEarliest()
	}
}

func (c *avatarMemoryCache) prune(now time.Time) {
	for key, entry := range c.entries {
		if !now.Before(entry.expires) {
			delete(c.entries, key)
		}
	}
}

func (c *avatarMemoryCache) evictEarliest() {
	var victim string
	var earliest time.Time
	for key, entry := range c.entries {
		if victim == "" || entry.expires.Before(earliest) {
			victim, earliest = key, entry.expires
		}
	}
	if victim != "" {
		delete(c.entries, victim)
	}
}
