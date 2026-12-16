package pluginkit

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type avatarTestStore struct {
	mu    sync.Mutex
	data  map[string][]byte
	ttls  map[string]time.Duration
	reads int
}

func newAvatarTestStore() *avatarTestStore {
	return &avatarTestStore{data: map[string][]byte{}, ttls: map[string]time.Duration{}}
}

func (s *avatarTestStore) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	value, ok := s.data[key]
	if !ok {
		return nil, sdk.ErrKeyNotFound
	}
	return append([]byte(nil), value...), nil
}

func (s *avatarTestStore) Set(_ context.Context, key string, value []byte, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[key] = append([]byte(nil), value...)
	s.ttls[key] = ttl
	return nil
}

func (s *avatarTestStore) SetNX(context.Context, string, []byte, time.Duration) (bool, error) {
	return false, errors.New("not implemented")
}

func (s *avatarTestStore) CompareAndSwap(context.Context, string, []byte, []byte, time.Duration) (bool, error) {
	return false, errors.New("not implemented")
}

func (s *avatarTestStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, key)
	delete(s.ttls, key)
	return nil
}

func (s *avatarTestStore) ttl(key string) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ttls[key]
}

func avatarPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	picture := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			picture.SetNRGBA(x, y, color.NRGBA{R: uint8(20 + x%40), G: uint8(80 + y%60), B: 210, A: 255})
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func avatarServer(t *testing.T, payload []byte, failPrimary bool, delay time.Duration) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		size, _ := strconv.Atoi(request.URL.Query().Get("s"))
		if failPrimary && size == QQAvatarPrimarySize {
			http.NotFound(writer, request)
			return
		}
		if delay > 0 {
			time.Sleep(delay)
		}
		writer.Header().Set("Content-Type", "image/png")
		_, _ = writer.Write(payload)
	}))
	t.Cleanup(server.Close)
	return server, &requests
}

func avatarTestEndpoint(serverURL string) QQAvatarEndpoint {
	return func(userID int64, size int) string {
		return serverURL + "/avatar?nk=" + strconv.FormatInt(userID, 10) + "&s=" + strconv.Itoa(size)
	}
}

func decodeAvatarURI(t *testing.T, uri string) (width, height int) {
	t.Helper()
	if !strings.HasPrefix(uri, "data:image/jpeg;base64,") {
		t.Fatalf("avatar URI prefix = %q", uri[:min(len(uri), 32)])
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(uri, "data:image/jpeg;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return config.Width, config.Height
}

func TestQQAvatarFetcherDownloadsScalesAndCaches(t *testing.T) {
	server, requests := avatarServer(t, avatarPNG(t, 640, 640), false, 0)
	fetcher := &AvatarFetcher{Client: server.Client(), Endpoint: avatarTestEndpoint(server.URL)}

	uri, err := fetcher.Fetch(context.Background(), 42)
	if err != nil {
		t.Fatal(err)
	}
	width, height := decodeAvatarURI(t, uri)
	if width != QQAvatarOutputSize || height != QQAvatarOutputSize {
		t.Fatalf("avatar = %dx%d, want %dx%d", width, height, QQAvatarOutputSize, QQAvatarOutputSize)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("first fetch requests = %d, want 1", got)
	}
	if _, err := fetcher.Fetch(context.Background(), 42); err != nil {
		t.Fatal(err)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("hot cache requests = %d, want 1", got)
	}
}

func TestQQAvatarFetcherUsesKVStoreAcrossInstances(t *testing.T) {
	server, requests := avatarServer(t, avatarPNG(t, 640, 640), false, 0)
	store := newAvatarTestStore()
	fetcher := &AvatarFetcher{Client: server.Client(), Endpoint: avatarTestEndpoint(server.URL), Store: store}
	uri, err := fetcher.Fetch(context.Background(), 43)
	if err != nil {
		t.Fatal(err)
	}
	key := qqAvatarCacheKey(43)
	if !strings.HasPrefix(string(store.data[key]), "data:image/jpeg;base64,") {
		t.Fatal("fetched avatar was not persisted")
	}
	if got := store.ttl(key); got != QQAvatarCacheTTL {
		t.Fatalf("avatar TTL = %s, want %s", got, QQAvatarCacheTTL)
	}

	// A new fetcher must read the plugin-scoped store, not the process memory.
	cold := &AvatarFetcher{Client: server.Client(), Endpoint: avatarTestEndpoint(server.URL), Store: store}
	qqAvatarMemoryDelete(avatarTestEndpoint(server.URL)(43, QQAvatarPrimarySize) + "|" + qqAvatarCacheKey(43))
	if cached, err := cold.Fetch(context.Background(), 43); err != nil || cached != uri {
		t.Fatalf("store cache = %q, %v", cached, err)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("store cache made %d requests, want 1", got)
	}
}

func TestQQAvatarFetcherFallsBackToSmallSize(t *testing.T) {
	server, requests := avatarServer(t, avatarPNG(t, 100, 100), true, 0)
	fetcher := &AvatarFetcher{Client: server.Client(), Endpoint: avatarTestEndpoint(server.URL)}
	uri, err := fetcher.Fetch(context.Background(), 44)
	if err != nil {
		t.Fatal(err)
	}
	width, height := decodeAvatarURI(t, uri)
	if width != QQAvatarOutputSize || height != QQAvatarOutputSize {
		t.Fatalf("small fallback avatar = %dx%d", width, height)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("fallback requests = %d, want 2", got)
	}
}

// TestGroupAvatarUsesItsOwnCacheNamespace is the regression for the key
// collision: a group id equal to a user id must never share a KV record.
func TestGroupAvatarUsesItsOwnCacheNamespace(t *testing.T) {
	const id = int64(12345)
	payload := avatarPNG(t, 64, 64)
	var groupHits, userHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if strings.HasPrefix(request.URL.Path, "/gh/") {
			groupHits.Add(1)
		} else {
			userHits.Add(1)
		}
		writer.Header().Set("Content-Type", "image/png")
		_, _ = writer.Write(payload)
	}))
	t.Cleanup(server.Close)

	store := newAvatarTestStore()
	group := NewGroupAvatarFetcher(store)
	group.Client = server.Client()
	group.Endpoint = func(groupID int64, size int) string {
		return fmt.Sprintf("%s/gh/%d/%d/%d", server.URL, groupID, groupID, size)
	}
	user := NewAvatarFetcher(store)
	user.Client = server.Client()
	user.Endpoint = func(userID int64, size int) string {
		return fmt.Sprintf("%s/g?b=qq&nk=%d&s=%d", server.URL, userID, size)
	}

	groupURI, err := group.Fetch(context.Background(), id)
	if err != nil {
		t.Fatalf("group fetch: %v", err)
	}
	userURI, err := user.Fetch(context.Background(), id)
	if err != nil {
		t.Fatalf("user fetch: %v", err)
	}
	if !strings.HasPrefix(groupURI, "data:image/jpeg;base64,") || !strings.HasPrefix(userURI, "data:image/jpeg;base64,") {
		t.Fatal("a fetch did not return a JPEG data URI")
	}
	if groupHits.Load() != 1 || userHits.Load() != 1 {
		t.Fatalf("hits group=%d user=%d, want one each", groupHits.Load(), userHits.Load())
	}
	// Both namespaces hold their own record for the same numeric id.
	store.mu.Lock()
	_, hasGroup := store.data[GroupAvatarCachePrefix+"12345"]
	_, hasUser := store.data["avatar:qq:v1:12345"]
	groupCount := len(store.data)
	store.mu.Unlock()
	if !hasGroup || !hasUser {
		t.Fatalf("keys group=%v user=%v (total %d)", hasGroup, hasUser, groupCount)
	}
	if got := GroupAvatarEndpoint(777, 640); got != "https://p.qlogo.cn/gh/777/777/640" {
		t.Fatalf("GroupAvatarEndpoint = %q", got)
	}
	// The persisted group record answers a fresh fetcher without a new request.
	cached, err := NewGroupAvatarFetcher(store).Fetch(context.Background(), id)
	if err != nil || cached == "" {
		t.Fatalf("cached group fetch = %q,%v", cached, err)
	}
	if groupHits.Load() != 1 {
		t.Fatalf("group hits = %d, want the KV cache to answer", groupHits.Load())
	}
	if _, err := NewGroupAvatarFetcher(store).Fetch(context.Background(), 0); err == nil {
		t.Fatal("a zero group id reached the network")
	}
}

func TestQQAvatarFetcherRejectsInvalidInputAndDegrades(t *testing.T) {
	server, requests := avatarServer(t, []byte("<html>not an image</html>"), false, 0)
	fetcher := &AvatarFetcher{Client: server.Client(), Endpoint: avatarTestEndpoint(server.URL)}
	for _, userID := range []int64{0, -1} {
		if uri, err := fetcher.Fetch(context.Background(), userID); err == nil || uri != "" {
			t.Fatalf("user %d = %q, %v", userID, uri, err)
		}
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("invalid ids made %d requests", got)
	}
	if uri, err := fetcher.Fetch(context.Background(), 45); err == nil || uri != "" {
		t.Fatalf("invalid payload = %q, %v", uri, err)
	}
}

func TestQQAvatarFetcherLiveQLogo(t *testing.T) {
	if os.Getenv("OTONASHI_QQLOGO_LIVE") == "" {
		t.Skip("set OTONASHI_QQLOGO_LIVE=1 to probe q1.qlogo.cn")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	uri, err := FetchQQAvatarDataURI(ctx, 10001)
	if err != nil {
		t.Fatal(err)
	}
	if width, height := decodeAvatarURI(t, uri); width != QQAvatarOutputSize || height != QQAvatarOutputSize {
		t.Fatalf("live avatar = %dx%d", width, height)
	}
	if len(uri) > qqAvatarMaxOutputBytes*2 {
		t.Fatalf("live data uri = %d bytes", len(uri))
	}
}

func TestQQAvatarFetcherSingleFlight(t *testing.T) {
	server, requests := avatarServer(t, avatarPNG(t, 640, 640), false, 30*time.Millisecond)
	fetcher := &AvatarFetcher{Client: server.Client(), Endpoint: avatarTestEndpoint(server.URL)}
	const callers = 8
	start := make(chan struct{})
	errs := make(chan error, callers)
	var wait sync.WaitGroup
	for range callers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			_, err := fetcher.Fetch(context.Background(), 46)
			errs <- err
		}()
	}
	close(start)
	wait.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("singleflight requests = %d, want 1", got)
	}
}

func qqAvatarMemoryDelete(key string) {
	qqAvatarMemory.mu.Lock()
	defer qqAvatarMemory.mu.Unlock()
	delete(qqAvatarMemory.entries, key)
}
