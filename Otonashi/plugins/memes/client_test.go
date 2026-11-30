package memes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// testPNG builds a tiny valid PNG for the fake generator.
func testPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

// memeServer records calls and lets each test script the generator's answer.
type memeServer struct {
	*httptest.Server
	calls          atomic.Int64
	mu             sync.Mutex
	lastForm       map[string][]string
	lastFiles      int
	lastImageTypes []string
	lastPath       string
	release        chan struct{}
}

func newMemeServer(t *testing.T, body []byte, status int) *memeServer {
	t.Helper()
	srv := &memeServer{lastForm: map[string][]string{}}
	srv.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv.calls.Add(1)
		srv.mu.Lock()
		srv.lastPath = r.URL.Path
		if err := r.ParseMultipartForm(32 << 20); err == nil && r.MultipartForm != nil {
			srv.lastForm = r.MultipartForm.Value
			srv.lastFiles = len(r.MultipartForm.File["images"])
			for _, fh := range r.MultipartForm.File["images"] {
				srv.lastImageTypes = append(srv.lastImageTypes, fh.Header.Get("Content-Type"))
			}
		}
		release := srv.release
		srv.mu.Unlock()
		if release != nil {
			<-release
		}
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (s *memeServer) client(t *testing.T, opts memeClientOptions) *memeClient {
	t.Helper()
	if opts.BaseURL == "" {
		opts.BaseURL = s.Server.URL + "/memes/"
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return newMemeClient(opts)
}

func testEntry() *memeEntry {
	return &memeEntry{Key: "petpet", MinImages: 1, Keywords: []string{"摸摸"}}
}

// TestMemeClientGeneratePostsForm pins the remote meme-generator wire format:
// POST {base}/{key}/ with repeated images/texts parts and one args JSON part.
func TestMemeClientGeneratePostsForm(t *testing.T) {
	payload := testPNG(t)
	srv := newMemeServer(t, payload, http.StatusOK)
	client := srv.client(t, memeClientOptions{})
	got, err := client.Generate(context.Background(), memeRequest{
		Entry:    testEntry(),
		Images:   [][]byte{testPNG(t), testPNG(t)},
		Texts:    []string{"我去", "洛天依"},
		UserName: "小明",
	})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("Generate returned different bytes than the server sent")
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if srv.lastPath != "/memes/petpet/" {
		t.Fatalf("request path = %q, want /memes/petpet/", srv.lastPath)
	}
	if srv.lastFiles != 2 {
		t.Fatalf("images parts = %d, want 2", srv.lastFiles)
	}
	// The official generator rejects application/octet-stream uploads; every
	// image part must carry the detected image content type.
	for _, contentType := range srv.lastImageTypes {
		if contentType != "image/png" {
			t.Fatalf("image part content type = %q, want image/png", contentType)
		}
	}
	texts := srv.lastForm["texts"]
	if len(texts) != 2 || texts[0] != "我去" || texts[1] != "洛天依" {
		t.Fatalf("texts = %v, want [我去 洛天依]", texts)
	}
	args := srv.lastForm["args"]
	if len(args) != 1 {
		t.Fatalf("args parts = %v, want one JSON document", args)
	}
	decoded := decodeArgs(t, args[0])
	if decoded["circle"] != false {
		t.Fatalf("petpet args circle = %v, want false", decoded["circle"])
	}
}

// TestMemeClientGenerateCachesIdenticalRequests is the core speed-up: repeated
// identical generations are served from memory instead of the network.
func TestMemeClientGenerateCachesIdenticalRequests(t *testing.T) {
	payload := testPNG(t)
	srv := newMemeServer(t, payload, http.StatusOK)
	client := srv.client(t, memeClientOptions{CacheTTL: time.Minute})
	req := memeRequest{Entry: testEntry(), Images: [][]byte{{1}}, Texts: []string{"同样"}, UserName: "小明"}
	for i := 0; i < 3; i++ {
		if _, err := client.Generate(context.Background(), req); err != nil {
			t.Fatalf("Generate #%d: %v", i, err)
		}
	}
	if got := srv.calls.Load(); got != 1 {
		t.Fatalf("remote calls = %d, want 1 (cache hit)", got)
	}
}

// TestMemeClientGenerateDifferentTextsBypassCache proves the cache key covers
// user input; caching must never swap one user's text for another's.
func TestMemeClientGenerateDifferentTextsBypassCache(t *testing.T) {
	srv := newMemeServer(t, testPNG(t), http.StatusOK)
	client := srv.client(t, memeClientOptions{CacheTTL: time.Minute})
	for _, text := range []string{"甲", "乙"} {
		if _, err := client.Generate(context.Background(), memeRequest{
			Entry: testEntry(), Images: [][]byte{{1}}, Texts: []string{text}, UserName: "小明",
		}); err != nil {
			t.Fatalf("Generate(%s): %v", text, err)
		}
	}
	if got := srv.calls.Load(); got != 2 {
		t.Fatalf("remote calls = %d, want 2", got)
	}
}

// TestMemeClientSingleflightMergesConcurrent merges overlapping identical
// requests so a burst of the same meme costs exactly one remote call.
func TestMemeClientSingleflightMergesConcurrent(t *testing.T) {
	srv := newMemeServer(t, testPNG(t), http.StatusOK)
	srv.release = make(chan struct{})
	client := srv.client(t, memeClientOptions{CacheTTL: time.Minute})
	req := memeRequest{Entry: testEntry(), Images: [][]byte{{9}}, Texts: []string{"合并"}, UserName: "小明"}
	const workers = 5
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := client.Generate(context.Background(), req)
			errs <- err
		}()
	}
	// Let every goroutine arrive before releasing the single remote call.
	time.Sleep(100 * time.Millisecond)
	close(srv.release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Generate: %v", err)
		}
	}
	if got := srv.calls.Load(); got != 1 {
		t.Fatalf("remote calls = %d, want 1 (singleflight)", got)
	}
}

// TestMemeClientConcurrencyLimit protects dispatch latency: when every slot is
// busy the plugin fails fast instead of queueing unbounded remote work.
func TestMemeClientConcurrencyLimit(t *testing.T) {
	srv := newMemeServer(t, testPNG(t), http.StatusOK)
	srv.release = make(chan struct{})
	client := srv.client(t, memeClientOptions{MaxConcurrent: 1, CacheTTL: time.Minute})
	first := make(chan error, 1)
	go func() {
		_, err := client.Generate(context.Background(), memeRequest{
			Entry: testEntry(), Images: [][]byte{{1}}, Texts: []string{"占槽"}, UserName: "小明",
		})
		first <- err
	}()
	// Wait until the first request is inside the server.
	for srv.calls.Load() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	_, err := client.Generate(context.Background(), memeRequest{
		Entry: testEntry(), Images: [][]byte{{2}}, Texts: []string{"第二个"}, UserName: "小明",
	})
	if !errors.Is(err, errMemeBusy) {
		t.Fatalf("second Generate error = %v, want errMemeBusy", err)
	}
	close(srv.release)
	if err := <-first; err != nil {
		t.Fatalf("first Generate: %v", err)
	}
}

// TestMemeClientCacheTTLExpires uses an injected clock to prove stale entries
// are regenerated rather than served forever.
func TestMemeClientCacheTTLExpires(t *testing.T) {
	srv := newMemeServer(t, testPNG(t), http.StatusOK)
	now := time.Unix(1700000000, 0)
	client := srv.client(t, memeClientOptions{
		CacheTTL: time.Minute,
		Now:      func() time.Time { return now },
	})
	req := memeRequest{Entry: testEntry(), Images: [][]byte{{1}}, Texts: []string{"过期"}, UserName: "小明"}
	if _, err := client.Generate(context.Background(), req); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	now = now.Add(2 * time.Minute)
	if _, err := client.Generate(context.Background(), req); err != nil {
		t.Fatalf("Generate after TTL: %v", err)
	}
	if got := srv.calls.Load(); got != 2 {
		t.Fatalf("remote calls = %d, want 2 after TTL expiry", got)
	}
}

// TestMemeClientRejectsNonImageResponse keeps remote garbage away from the
// protocol side: a 200 response that is not a decodable image is an error.
func TestMemeClientRejectsNonImageResponse(t *testing.T) {
	srv := newMemeServer(t, []byte("not an image"), http.StatusOK)
	client := srv.client(t, memeClientOptions{})
	_, err := client.Generate(context.Background(), memeRequest{Entry: testEntry(), Images: [][]byte{{1}}})
	if !errors.Is(err, errMemeInvalidImage) {
		t.Fatalf("Generate error = %v, want errMemeInvalidImage", err)
	}
}

// TestMemeClientParamError separates user-fixable 4xx answers (the legacy
// "至少需要 N 张图片，M 个文字描述" reply) from remote 5xx outages.
func TestMemeClientParamError(t *testing.T) {
	srv := newMemeServer(t, []byte("bad request"), http.StatusBadRequest)
	client := srv.client(t, memeClientOptions{})
	_, err := client.Generate(context.Background(), memeRequest{Entry: testEntry()})
	var paramErr *memeParamError
	if !errors.As(err, &paramErr) {
		t.Fatalf("Generate error = %v, want *memeParamError", err)
	}
	if paramErr.Status != http.StatusBadRequest {
		t.Fatalf("param error status = %d, want 400", paramErr.Status)
	}
}

// TestMemeClientUnknownTemplate proves 404 is classified separately from the
// parameter-count error so users are not told to add images that cannot help.
func TestMemeClientUnknownTemplate(t *testing.T) {
	srv := newMemeServer(t, []byte("not found"), http.StatusNotFound)
	client := srv.client(t, memeClientOptions{})
	_, err := client.Generate(context.Background(), memeRequest{Entry: testEntry()})
	if !errors.Is(err, errMemeUnknownTemplate) {
		t.Fatalf("Generate error = %v, want errMemeUnknownTemplate", err)
	}
}

func TestMemeClientServerError(t *testing.T) {
	srv := newMemeServer(t, []byte("boom"), http.StatusInternalServerError)
	client := srv.client(t, memeClientOptions{})
	_, err := client.Generate(context.Background(), memeRequest{Entry: testEntry()})
	if !errors.Is(err, errMemeUnavailable) {
		t.Fatalf("Generate error = %v, want errMemeUnavailable", err)
	}
}

// TestMemeClientFetchImageLimit bounds avatar / message-image downloads so a
// hostile or broken image host cannot exhaust memory.
func TestMemeClientFetchImageLimit(t *testing.T) {
	big := bytes.Repeat([]byte{7}, 3<<20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(big)
	}))
	defer srv.Close()
	client := newMemeClient(memeClientOptions{BaseURL: srv.URL + "/memes/", Now: time.Now})
	_, err := client.fetchImage(context.Background(), srv.URL+"/avatar.png")
	if err == nil {
		t.Fatal("fetchImage accepted an oversized body")
	}
}

// TestMemeClientGenerateContextCancel proves in-flight work respects the
// dispatcher's handler timeout instead of hanging the partition.
func TestMemeClientGenerateContextCancel(t *testing.T) {
	srv := newMemeServer(t, testPNG(t), http.StatusOK)
	srv.release = make(chan struct{})
	defer close(srv.release)
	client := srv.client(t, memeClientOptions{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := client.Generate(ctx, memeRequest{Entry: testEntry(), Images: [][]byte{{1}}})
		done <- err
	}()
	for srv.calls.Load() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Generate succeeded after cancellation")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Generate ignored context cancellation")
	}
}

// BenchmarkMemeClientCacheHit shows the cost of a fully warm generation.
func BenchmarkMemeClientCacheHit(b *testing.B) {
	payload := testPNG(&testing.T{})
	srv := newMemeServer(&testing.T{}, payload, http.StatusOK)
	client := srv.client(&testing.T{}, memeClientOptions{CacheTTL: time.Hour})
	req := memeRequest{Entry: testEntry(), Images: [][]byte{{1}}, Texts: []string{"基准"}, UserName: "小明"}
	if _, err := client.Generate(context.Background(), req); err != nil {
		b.Fatalf("warm Generate: %v", err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := client.Generate(context.Background(), req); err != nil {
			b.Fatalf("Generate: %v", err)
		}
	}
}

// TestMemeCacheEvictionKeepsBounds guards the memory budget directly.
func TestMemeCacheEvictionKeepsBounds(t *testing.T) {
	cache := newMemeCache(2, 1<<20, time.Hour, time.Now)
	for i := 0; i < 5; i++ {
		cache.Set(fmt.Sprintf("k%d", i), []byte{byte(i)})
	}
	if got := cache.Len(); got > 2 {
		t.Fatalf("cache length = %d, want at most 2", got)
	}
	if _, ok := cache.Get("k0"); ok {
		t.Fatal("oldest entry was not evicted")
	}
}
