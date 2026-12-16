package logier

// illustration_internal_test.go covers the provider's selection chain, cache
// bounds, HTTP hardening and single-flight behaviour without touching the real
// network. Every HTTP test uses httptest on loopback and must opt in with
// allow_private_hosts, which also proves the default denial.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type illustrationMemoryValue struct {
	data    []byte
	expires time.Time
}

// illustrationMemoryStore is a tiny KVStore for rotation tests; it implements
// the full sdk.KVStore contract without pulling the storage adapter into this
// package's test binary.
type illustrationMemoryStore struct {
	mu     sync.Mutex
	values map[string]illustrationMemoryValue
}

func newIllustrationMemoryStore() *illustrationMemoryStore {
	return &illustrationMemoryStore{values: map[string]illustrationMemoryValue{}}
}

func (s *illustrationMemoryStore) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.values[key]
	if !ok || (!value.expires.IsZero() && !time.Now().Before(value.expires)) {
		delete(s.values, key)
		return nil, sdk.ErrKeyNotFound
	}
	return append([]byte(nil), value.data...), nil
}

func (s *illustrationMemoryStore) Set(_ context.Context, key string, value []byte, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	expires := time.Time{}
	if ttl > 0 {
		expires = time.Now().Add(ttl)
	}
	s.values[key] = illustrationMemoryValue{data: append([]byte(nil), value...), expires: expires}
	return nil
}

func (s *illustrationMemoryStore) SetNX(_ context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.values[key]; ok && (existing.expires.IsZero() || time.Now().Before(existing.expires)) {
		return false, nil
	}
	expires := time.Time{}
	if ttl > 0 {
		expires = time.Now().Add(ttl)
	}
	s.values[key] = illustrationMemoryValue{data: append([]byte(nil), value...), expires: expires}
	return true, nil
}

func (s *illustrationMemoryStore) CompareAndSwap(_ context.Context, key string, expectedOld, newValue []byte, ttl time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.values[key]
	if !ok || !bytes.Equal(existing.data, expectedOld) {
		return false, nil
	}
	expires := time.Time{}
	if ttl > 0 {
		expires = time.Now().Add(ttl)
	}
	s.values[key] = illustrationMemoryValue{data: append([]byte(nil), newValue...), expires: expires}
	return true, nil
}

func (s *illustrationMemoryStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, key)
	return nil
}

type illustrationStaticView struct {
	fields map[string]json.RawMessage
}

func (v illustrationStaticView) Revision() uint64 { return 1 }

func (v illustrationStaticView) Get(key string) (json.RawMessage, bool) {
	value, ok := v.fields[key]
	return value, ok
}

func illustrationView(t *testing.T, fields map[string]any) sdk.ConfigView {
	t.Helper()
	view := illustrationStaticView{fields: map[string]json.RawMessage{}}
	for key, value := range fields {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		view.fields[key] = raw
	}
	return view
}

type illustrationClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *illustrationClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *illustrationClock) Advance(delta time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(delta)
}

func illustrationPNG(t *testing.T, width, height int, fill color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetRGBA(x, y, fill)
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, img); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

// illustrationGrayPNG keeps large dimension fixtures cheap: a solid Gray PNG
// decodes to one byte per pixel and still exercises the full-decode path.
func illustrationGrayPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, width, height))
	for i := range img.Pix {
		img.Pix[i] = 0x80
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, img); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

// illustrationDefaultFixture is an explicit, real PNG supplied by a test
// embedding. It stands in only for a host-provided default; production has no
// self-drawn SVG fallback.
func illustrationDefaultFixture(t *testing.T) Illustration {
	t.Helper()
	return Illustration{
		Data:   illustrationPNG(t, 32, 24, color.RGBA{R: 180, G: 150, B: 90, A: 255}),
		MIME:   "image/png",
		Width:  32,
		Height: 24,
		ID:     "explicit-default-fixture",
		Source: "default",
	}
}

func illustrationSequence(values ...int) func(int) int {
	var mu sync.Mutex
	index := 0
	return func(n int) int {
		mu.Lock()
		defer mu.Unlock()
		value := values[index%len(values)]
		index++
		if value < 0 {
			value = -value
		}
		return value % n
	}
}

func TestIllustrationSettingsParse(t *testing.T) {
	view := illustrationView(t, map[string]any{
		"remote_enabled":      "true",
		"allow_private_hosts": true,
		"sources": []string{
			"http://example.com/one.jpg",
			" https://example.com/two.png ",
			"relative/path.png",
			`\\server\share\card.png`,
			`C:\pics\cards`,
			"",
		},
	})
	settings := illustrationSettingsFrom(view)
	if !settings.RemoteEnabled || !settings.AllowPrivate {
		t.Fatalf("settings flags = %+v", settings)
	}
	if len(settings.RemoteSources) != 2 {
		t.Fatalf("remote sources = %v, want 2", settings.RemoteSources)
	}
	if settings.RemoteSources[1] != "https://example.com/two.png" {
		t.Fatalf("trimmed source = %q", settings.RemoteSources[1])
	}
	if len(settings.LocalPaths) != 1 || settings.LocalPaths[0] != `C:\pics\cards` {
		t.Fatalf("local paths = %v, want only the absolute path", settings.LocalPaths)
	}
}

func TestIllustrationSettingsReadsNewDirectoryAndURLKeys(t *testing.T) {
	view := illustrationView(t, map[string]any{
		"illustration_dir":            `C:\pics\gallery`,
		"illustration_urls":           []string{"https://example.com/random.jpg", "not-a-url"},
		"remote_illustration_enabled": false,
		"remote_enabled":              true,
		"sources":                     []string{"https://legacy.example.com/pic.png"},
	})
	settings := illustrationSettingsFrom(view)
	if !settings.LocalDirSet || settings.LocalDir != `C:\pics\gallery` {
		t.Fatalf("illustration_dir = %q set=%v", settings.LocalDir, settings.LocalDirSet)
	}
	if settings.RemoteEnabled {
		t.Fatal("remote_illustration_enabled=false must override legacy remote_enabled")
	}
	if len(settings.RemoteSources) != 2 || settings.RemoteSources[1] != "https://example.com/random.jpg" {
		t.Fatalf("remote sources = %v", settings.RemoteSources)
	}
	if !settings.usesPluginRemote("https://example.com/random.jpg") {
		t.Fatal("illustration_urls entry was not marked for pluginkit")
	}
	if settings.usesPluginRemote("https://legacy.example.com/pic.png") {
		t.Fatal("legacy sources entry was marked for pluginkit")
	}
	paths := settings.localPaths(`C:\default\gallery`)
	if len(paths) != 1 || paths[0] != `C:\pics\gallery` {
		t.Fatalf("resolved local paths = %v", paths)
	}
}

func TestIllustrationSettingsCapsSourceCounts(t *testing.T) {
	var sources []string
	for i := 0; i < 12; i++ {
		sources = append(sources, fmt.Sprintf("https://example.com/%d.png", i))
	}
	settings := illustrationSettingsFrom(illustrationView(t, map[string]any{"sources": sources, "remote_enabled": true}))
	if len(settings.RemoteSources) != illustrationMaxSources {
		t.Fatalf("remote sources = %d, want %d", len(settings.RemoteSources), illustrationMaxSources)
	}
}

func TestIllustrationUsesOnlyAbsoluteLocalMaterial(t *testing.T) {
	dir := t.TempDir()
	files := []struct {
		name string
		rgba color.RGBA
	}{
		{"a.png", color.RGBA{R: 220, A: 255}},
		{"b.png", color.RGBA{G: 200, A: 255}},
		{"c.png", color.RGBA{B: 210, A: 255}},
	}
	for _, file := range files {
		if err := os.WriteFile(filepath.Join(dir, file.name), illustrationPNG(t, 60, 30, file.rgba), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A non-image entry must be skipped, not fail the whole directory.
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("not an image"), 0o644); err != nil {
		t.Fatal(err)
	}

	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return illustrationView(t, map[string]any{"sources": []string{dir}})
		},
		RandIntn: illustrationSequence(0, 1, 2),
	})
	seen := map[string]bool{}
	for i := 0; i < 12; i++ {
		image, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "sign", AccountID: 1, GroupID: 1})
		if err != nil {
			t.Fatal(err)
		}
		if image.Source != "local" {
			t.Fatalf("source = %q, want local", image.Source)
		}
		seen[illustrationKey(image.Data)] = true
	}
	if len(seen) != len(files) {
		t.Fatalf("distinct local images = %d, want %d (random selection must not pin one file)", len(seen), len(files))
	}
}

func TestIllustrationLocalMaterialBeatsRemoteSources(t *testing.T) {
	dir := t.TempDir()
	localBytes := illustrationPNG(t, 40, 40, color.RGBA{R: 10, G: 120, B: 60, A: 255})
	if err := os.WriteFile(filepath.Join(dir, "local.png"), localBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(illustrationPNG(t, 40, 40, color.RGBA{R: 240, A: 255}))
	}))
	defer server.Close()

	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return illustrationView(t, map[string]any{
				"remote_enabled":      true,
				"allow_private_hosts": true,
				"sources":             []string{dir, server.URL + "/remote.png"},
			})
		},
	})
	image, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "sign", AccountID: 1, GroupID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(image.Data, localBytes) {
		t.Fatalf("illustration = %q, want configured local material instead of the remote source", image.Source)
	}
	if hits.Load() != 0 {
		t.Fatal("a configured local pool must not trigger a remote download")
	}
}

func TestIllustrationFetchesRemoteThenServesValidatedCache(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(illustrationPNG(t, 80, 40, color.RGBA{G: 180, A: 255}))
	}))
	defer server.Close()

	clock := &illustrationClock{now: time.Date(2026, 11, 17, 9, 0, 0, 0, time.Local)}
	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return illustrationView(t, map[string]any{
				"remote_enabled":      true,
				"allow_private_hosts": true,
				"sources":             []string{server.URL + "/one.png"},
			})
		},
		Now: clock.Now,
	})
	request := IllustrationRequest{Kind: "sign", AccountID: 7, GroupID: 100}

	first, err := provider.Illustration(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if first.Source == "builtin" || first.Width != 80 || first.Height != 40 {
		t.Fatalf("first illustration = %+v", first)
	}
	second, err := provider.Illustration(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first.Data, second.Data) {
		t.Fatal("second request did not reuse the validated cache")
	}
	if hits.Load() != 1 {
		t.Fatalf("remote hits = %d, want 1: a warm cache must not download again", hits.Load())
	}
	clock.Advance(illustrationCacheTTL + time.Minute)
	if _, err := provider.Illustration(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 2 {
		t.Fatalf("remote hits after TTL = %d, want 2", hits.Load())
	}
}

func TestIllustrationMergesConcurrentFetchForOneSource(t *testing.T) {
	var hits atomic.Int32
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		<-release
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(illustrationPNG(t, 30, 30, color.RGBA{R: 30, G: 90, B: 200, A: 255}))
	}))
	defer server.Close()

	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return illustrationView(t, map[string]any{
				"remote_enabled":      true,
				"allow_private_hosts": true,
				"sources":             []string{server.URL + "/shared.png"},
			})
		},
	})
	const callers = 8
	var started sync.WaitGroup
	started.Add(callers)
	results := make(chan Illustration, callers)
	errs := make(chan error, callers)
	for i := 0; i < callers; i++ {
		go func() {
			started.Done()
			image, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "sign", AccountID: 9, GroupID: 1})
			if err != nil {
				errs <- err
				return
			}
			results <- image
		}()
	}
	started.Wait()
	// Give the first caller time to become the flight leader before releasing.
	time.Sleep(50 * time.Millisecond)
	close(release)
	for i := 0; i < callers; i++ {
		select {
		case err := <-errs:
			t.Fatal(err)
		case image := <-results:
			if image.Source == "builtin" {
				t.Fatal("caller fell back to the built-in picture instead of the merged download")
			}
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("remote hits = %d, want 1 merged request", hits.Load())
	}
}

func TestIllustrationCancelledCallerKeepsOtherWaiter(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(150 * time.Millisecond)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(illustrationPNG(t, 30, 30, color.RGBA{G: 100, A: 255}))
	}))
	defer server.Close()

	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return illustrationView(t, map[string]any{
				"remote_enabled":      true,
				"allow_private_hosts": true,
				"sources":             []string{server.URL + "/slow.png"},
			})
		},
	})
	request := IllustrationRequest{Kind: "sign", AccountID: 9, GroupID: 1}
	waiter := make(chan Illustration, 1)
	go func() {
		image, err := provider.Illustration(context.Background(), request)
		if err != nil {
			waiter <- Illustration{}
			return
		}
		waiter <- image
	}()
	time.Sleep(20 * time.Millisecond)
	cancelCtx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, err := provider.Illustration(cancelCtx, request); err == nil {
		t.Fatal("cancelled caller returned a successful download")
	}
	select {
	case image := <-waiter:
		if image.Source == "builtin" {
			t.Fatal("waiter was cancelled by another caller's context")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waiter never received the merged download")
	}
	if hits.Load() != 1 {
		t.Fatalf("remote hits = %d, want 1", hits.Load())
	}
}

func TestIllustrationInvalidPayloadDegradesAndBacksOff(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("<html>not an image</html>"))
	}))
	defer server.Close()

	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return illustrationView(t, map[string]any{
				"remote_enabled":      true,
				"allow_private_hosts": true,
				"sources":             []string{server.URL + "/broken.jpg"},
			})
		},
		Default: illustrationDefaultFixture(t),
	})
	request := IllustrationRequest{Kind: "sign", AccountID: 1, GroupID: 1}
	for i := 0; i < 2; i++ {
		image, err := provider.Illustration(context.Background(), request)
		if err != nil {
			t.Fatal(err)
		}
		if image.Source != "default" || len(image.Data) == 0 {
			t.Fatalf("invalid payload degraded to %q, want an explicit real default", image.Source)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("remote hits = %d, want 1: a failed source must be briefly backed off", hits.Load())
	}
}

func TestIllustrationHTMLContentTypeIsRejectedWithoutReading(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html>redirect page</html>")
	}))
	defer server.Close()

	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return illustrationView(t, map[string]any{
				"remote_enabled":      true,
				"allow_private_hosts": true,
				"sources":             []string{server.URL + "/page.html"},
			})
		},
		Default: illustrationDefaultFixture(t),
	})
	image, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "fortune", AccountID: 1, GroupID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if image.Source != "default" {
		t.Fatalf("source = %q, want an explicit real default", image.Source)
	}
}

func TestIllustrationRedirectPolicy(t *testing.T) {
	var requests atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Path {
		case "/short/a":
			http.Redirect(w, r, "/short/b", http.StatusFound)
		case "/short/b":
			http.Redirect(w, r, "/short/c", http.StatusFound)
		case "/short/c":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(illustrationPNG(t, 20, 20, color.RGBA{R: 1, G: 2, B: 3, A: 255}))
		case "/long/a":
			http.Redirect(w, r, "/long/b", http.StatusFound)
		case "/long/b":
			http.Redirect(w, r, "/long/c", http.StatusFound)
		case "/long/c":
			http.Redirect(w, r, "/long/d", http.StatusFound)
		case "/long/d":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(illustrationPNG(t, 20, 20, color.RGBA{R: 1, G: 2, B: 3, A: 255}))
		default:
			http.NotFound(w, r)
		}
	})
	server := httptest.NewServer(handler)
	defer server.Close()

	providerFor := func(source string) IllustrationProvider {
		return NewIllustrationProvider(IllustrationOptions{
			ConfigFor: func(int64, int64) sdk.ConfigView {
				return illustrationView(t, map[string]any{
					"remote_enabled":      true,
					"allow_private_hosts": true,
					"sources":             []string{source},
				})
			},
			Default: illustrationDefaultFixture(t),
		})
	}
	image, err := providerFor(server.URL+"/short/a").Illustration(context.Background(), IllustrationRequest{Kind: "sign"})
	if err != nil {
		t.Fatal(err)
	}
	if image.Source == "default" {
		t.Fatal("two redirects should still reach the image")
	}
	image, err = providerFor(server.URL+"/long/a").Illustration(context.Background(), IllustrationRequest{Kind: "sign"})
	if err != nil {
		t.Fatal(err)
	}
	if image.Source != "default" {
		t.Fatal("three redirects must be rejected")
	}
}

func TestIllustrationBlocksPrivateAddressByDefault(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(illustrationPNG(t, 20, 20, color.RGBA{B: 200, A: 255}))
	}))
	defer server.Close()

	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return illustrationView(t, map[string]any{
				"remote_enabled": true,
				"sources":        []string{server.URL + "/private.png"},
			})
		},
		Default: illustrationDefaultFixture(t),
	})
	image, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "sign"})
	if err != nil {
		t.Fatal(err)
	}
	if image.Source != "default" {
		t.Fatalf("source = %q, want an explicit real default", image.Source)
	}
	if hits.Load() != 0 {
		t.Fatal("a loopback source must be rejected before any request is sent")
	}
}

func TestIllustrationOversizeBodyIsRejected(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Content-Length", strconv.Itoa(illustrationMaxInlineBytes+1))
		_, _ = w.Write(bytes.Repeat([]byte{0x89}, illustrationMaxInlineBytes+1))
	}))
	defer server.Close()

	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return illustrationView(t, map[string]any{
				"remote_enabled":      true,
				"allow_private_hosts": true,
				"sources":             []string{server.URL + "/big.png"},
			})
		},
		Default: illustrationDefaultFixture(t),
	})
	image, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "sign"})
	if err != nil {
		t.Fatal(err)
	}
	if image.Source != "default" {
		t.Fatal("oversize body must degrade to an explicit real default")
	}
	if hits.Load() != 1 {
		t.Fatalf("hits = %d", hits.Load())
	}
}

func TestIllustrationDimensionBudgetIsIndependentFromEmoji(t *testing.T) {
	// 4000x3000 = 12M pixels: above emoji's 8Mi and below the illustration 16M
	// budget. The fixture must pass the illustration validator and still be
	// rejected by the emoji validator.
	twelveMillion := illustrationGrayPNG(t, 4000, 3000)
	validated, err := illustrationValidate(twelveMillion)
	if err != nil {
		t.Fatalf("illustration validator rejected a 12M-pixel PNG: %v", err)
	}
	if validated.Width != 4000 || validated.Height != 3000 || validated.MIME != "image/png" {
		t.Fatalf("validated fixture = %dx%d %s", validated.Width, validated.Height, validated.MIME)
	}
	if err := emojiImageValidateBytes(twelveMillion); err == nil {
		t.Fatal("emoji validator accepted a 12M-pixel PNG; its 8Mi contract must stay unchanged")
	}

	// 4200x4000 = 16.8M pixels: over the illustration budget, rejected before a
	// full decode.
	overBudget := illustrationGrayPNG(t, 4200, 4000)
	if _, err := illustrationValidate(overBudget); err == nil {
		t.Fatal("illustration validator accepted a 16.8M-pixel PNG")
	} else if !errors.Is(err, errIllustrationDimensions) {
		t.Fatalf("over-budget error = %v, want errIllustrationDimensions", err)
	} else if reason := illustrationErrorReason(err); reason != "dimensions over budget" {
		t.Fatalf("over-budget reason = %q", reason)
	}

	htmlBody := []byte("<html>not an image</html>")
	if _, err := illustrationValidate(htmlBody); err == nil {
		t.Fatal("illustration validator accepted an HTML body")
	} else if !errors.Is(err, errIllustrationInvalid) || errors.Is(err, errIllustrationDimensions) {
		t.Fatalf("HTML body error = %v, want invalid image, not dimensions", err)
	} else if reason := illustrationErrorReason(err); reason != "invalid image" {
		t.Fatalf("HTML body reason = %q", reason)
	}
}

func TestIllustrationCacheHonoursBoundsAndTTL(t *testing.T) {
	clock := &illustrationClock{now: time.Now()}
	cache := newIllustrationCache(clock.Now)
	cache.maxEntries = 2
	cache.maxBytes = 1 << 20
	for i := 0; i < 3; i++ {
		cache.add(Illustration{Data: illustrationPNG(t, 10, 10, color.RGBA{R: uint8(i * 40), A: 255}), MIME: "image/png"}, "s")
	}
	entries, _ := cache.size()
	if entries != 2 {
		t.Fatalf("cache entries = %d, want 2 (oldest must be evicted)", entries)
	}
	allowed := map[string]bool{"s": true}
	if _, ok := cache.randomSource(clock.Now(), illustrationSequence(0), allowed, true); !ok {
		t.Fatal("cache lookup failed for a configured source")
	}
	clock.Advance(illustrationCacheTTL + time.Minute)
	if _, ok := cache.randomSource(clock.Now(), illustrationSequence(0), allowed, true); ok {
		t.Fatal("expired cache entry was still served")
	}
}

func TestIllustrationCacheDoesNotServeAnotherAccountsSource(t *testing.T) {
	serverA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(illustrationPNG(t, 30, 30, color.RGBA{R: 200, A: 255}))
	}))
	defer serverA.Close()
	serverB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(illustrationPNG(t, 30, 30, color.RGBA{B: 200, A: 255}))
	}))
	defer serverB.Close()

	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(accountID, _ int64) sdk.ConfigView {
			switch accountID {
			case 101:
				return illustrationView(t, map[string]any{
					"remote_enabled": true, "allow_private_hosts": true,
					"sources": []string{serverA.URL + "/a.png"},
				})
			case 102:
				return illustrationView(t, map[string]any{
					"remote_enabled": true, "allow_private_hosts": true,
					"sources": []string{serverB.URL + "/b.png"},
				})
			default:
				return nil
			}
		},
		Default: illustrationDefaultFixture(t),
	})
	imageA, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "sign", AccountID: 101})
	if err != nil {
		t.Fatal(err)
	}
	imageB, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "sign", AccountID: 102})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(imageA.Data, imageB.Data) {
		t.Fatal("account B received account A's cached picture")
	}
	imageC, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "sign", AccountID: 103})
	if err != nil {
		t.Fatal(err)
	}
	if imageC.Source != "default" {
		t.Fatal("an account with no sources must not borrow another account's cache")
	}
}

func TestIllustrationAddressPolicy(t *testing.T) {
	cases := []struct {
		ip      string
		allowed bool
	}{
		{"127.0.0.1", false},
		{"10.1.2.3", false},
		{"172.16.5.4", false},
		{"192.168.0.10", false},
		{"169.254.1.1", false},
		{"100.64.0.1", false},
		{"0.0.0.0", false},
		{"::1", false},
		{"fc00::1", false},
		{"fe80::1", false},
		{"8.8.8.8", true},
		{"1.1.1.1", true},
		{"2001:4860:4860::8888", true},
	}
	for _, testCase := range cases {
		ip := net.ParseIP(testCase.ip)
		if ip == nil {
			t.Fatalf("parse %q", testCase.ip)
		}
		if got := illustrationAddressAllowed(ip, false); got != testCase.allowed {
			t.Fatalf("allowed(%s) = %v, want %v", testCase.ip, got, testCase.allowed)
		}
	}
	if !illustrationAddressAllowed(net.ParseIP("127.0.0.1"), true) {
		t.Fatal("explicit allow_private_hosts must permit loopback")
	}
}

func TestIllustrationSourceOrderCoversEveryEntry(t *testing.T) {
	provider := NewIllustrationProvider(IllustrationOptions{RandIntn: illustrationSequence(2)})
	sources := []string{"a", "b", "c"}
	order := provider.(*illustrationProvider).sourceOrder(sources)
	if len(order) != 3 || order[0] != "c" || order[1] != "a" || order[2] != "b" {
		t.Fatalf("order = %v", order)
	}
}

// TestIllustrationDoesNotReuseAnotherAccountsPrivateConnection is the
// 2026-11-18 review counterexample turned into a regression. Account 201 opts
// into private hosts and downloads from a loopback test server; account 202
// configures a different source on the same private host but never allowed it.
// With one shared Transport, account 202's GET rode account 201's warm
// connection and never dialled, so the address check never ran. Each policy now
// owns its own pool: account 202 must fall back to the built-in picture without
// sending a byte.
func TestIllustrationDoesNotReuseAnotherAccountsPrivateConnection(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(illustrationPNG(t, 60, 60, color.RGBA{R: 200, G: 90, B: 30, A: 255}))
	}))
	defer server.Close()

	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(accountID, _ int64) sdk.ConfigView {
			switch accountID {
			case 201:
				return illustrationView(t, map[string]any{
					"remote_enabled": true, "allow_private_hosts": true,
					"sources": []string{server.URL + "/account-201.png"},
				})
			case 202:
				return illustrationView(t, map[string]any{
					"remote_enabled": true,
					"sources":        []string{server.URL + "/account-202.png"},
				})
			default:
				return nil
			}
		},
		Default: illustrationDefaultFixture(t),
	})
	defer provider.(*illustrationProvider).Close()

	first, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "sign", AccountID: 201})
	if err != nil {
		t.Fatal(err)
	}
	if first.Source == "default" {
		t.Fatal("the private-enabled account could not download from its configured source")
	}
	second, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "sign", AccountID: 202})
	if err != nil {
		t.Fatal(err)
	}
	if second.Source != "default" {
		t.Fatalf("account 202 received %q from a private host it never allowed", second.Source)
	}
	if hits.Load() != 1 {
		t.Fatalf("remote hits = %d, want 1: the public-only account must not send a request", hits.Load())
	}
}

// TestIllustrationDoesNotMergeFetchesAcrossNetworkPolicies proves the
// single-flight key carries the policy too: a public-only caller must not wait
// for, or receive, a private caller's in-flight download of the same host.
func TestIllustrationDoesNotMergeFetchesAcrossNetworkPolicies(t *testing.T) {
	var hits atomic.Int32
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			started <- struct{}{}
			<-release
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(illustrationPNG(t, 30, 30, color.RGBA{R: 20, G: 160, B: 90, A: 255}))
	}))
	defer server.Close()

	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(accountID, _ int64) sdk.ConfigView {
			view := map[string]any{"remote_enabled": true, "sources": []string{server.URL + "/shared.png"}}
			if accountID == 211 {
				view["allow_private_hosts"] = true
			}
			return illustrationView(t, view)
		},
		Default: illustrationDefaultFixture(t),
	})
	defer provider.(*illustrationProvider).Close()

	private := make(chan Illustration, 1)
	go func() {
		image, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "sign", AccountID: 211})
		if err != nil {
			private <- Illustration{}
			return
		}
		private <- image
	}()
	<-started
	public, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "sign", AccountID: 212})
	if err != nil {
		t.Fatal(err)
	}
	if public.Source != "default" {
		t.Fatalf("public-only caller joined a private download: source = %q", public.Source)
	}
	close(release)
	if image := <-private; image.Source == "default" {
		t.Fatal("private-enabled caller did not get its picture")
	}
	if hits.Load() != 1 {
		t.Fatalf("remote hits = %d, want 1", hits.Load())
	}
}

// TestIllustrationRotatesBoundedRemotePool is the second half of the review:
// after the first download the cache pinned exactly one picture for the whole
// TTL, so a group saw the same illustration for ten minutes. The provider now
// keeps a small pool and tops it up in the background; a hit never downloads.
func TestIllustrationRotatesBoundedRemotePool(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		var fill color.RGBA
		switch r.URL.Path {
		case "/one.png":
			fill = color.RGBA{R: 210, A: 255}
		case "/two.png":
			fill = color.RGBA{G: 210, A: 255}
		case "/three.png":
			fill = color.RGBA{B: 210, A: 255}
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(illustrationPNG(t, 40, 20, fill))
	}))
	defer server.Close()

	clock := &illustrationClock{now: time.Date(2026, 11, 18, 9, 0, 0, 0, time.Local)}
	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return illustrationView(t, map[string]any{
				"remote_enabled": true, "allow_private_hosts": true,
				"sources": []string{server.URL + "/one.png", server.URL + "/two.png", server.URL + "/three.png"},
			})
		},
		Now: clock.Now, RandIntn: illustrationSequence(0, 1, 2),
	})
	internal := provider.(*illustrationProvider)
	defer internal.Close()

	request := IllustrationRequest{Kind: "sign", AccountID: 301, GroupID: 900}
	seen := map[string]bool{}
	for i := 0; i < 12; i++ {
		image, err := provider.Illustration(context.Background(), request)
		if err != nil {
			t.Fatal(err)
		}
		if image.Source == "builtin" {
			t.Fatal("the provider fell back to the built-in picture")
		}
		internal.waitRefills()
		seen[illustrationKey(image.Data)] = true
	}
	if len(seen) < 2 {
		t.Fatalf("distinct remote pictures = %d, want at least 2: the pool is pinned", len(seen))
	}
	if len(seen) != illustrationRemotePoolTarget {
		t.Fatalf("distinct remote pictures = %d, want %d (one per source, all distinct)", len(seen), illustrationRemotePoolTarget)
	}
	if hits.Load() != int32(illustrationRemotePoolTarget) {
		t.Fatalf("remote hits = %d, want one download per pooled picture (%d)", hits.Load(), illustrationRemotePoolTarget)
	}
	if usable := internal.cache.usableCount(clock.Now(), illustrationAllowedSources([]string{server.URL + "/one.png", server.URL + "/two.png", server.URL + "/three.png"}), true); usable != illustrationRemotePoolTarget {
		t.Fatalf("pool size = %d, want the bounded target %d", usable, illustrationRemotePoolTarget)
	}

	// A warm pool serves twelve more cards without touching the network.
	for i := 0; i < 12; i++ {
		if _, err := provider.Illustration(context.Background(), request); err != nil {
			t.Fatal(err)
		}
	}
	internal.waitRefills()
	if hits.Load() != int32(illustrationRemotePoolTarget) {
		t.Fatalf("remote hits = %d after warm calls, want %d", hits.Load(), illustrationRemotePoolTarget)
	}
}

// TestIllustrationRefillIsCoalescedAndCancellable covers the refill worker:
// concurrent cards start at most one top-up, and Close stops a download no
// caller is waiting for.
func TestIllustrationRefillIsCoalescedAndCancellable(t *testing.T) {
	var hits atomic.Int32
	started := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/slow.png" {
			started <- struct{}{}
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(illustrationPNG(t, 20, 20, color.RGBA{R: 120, G: 40, B: 200, A: 255}))
	}))
	defer server.Close()

	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return illustrationView(t, map[string]any{
				"remote_enabled": true, "allow_private_hosts": true,
				"sources": []string{server.URL + "/fast.png", server.URL + "/slow.png"},
			})
		},
		RandIntn: illustrationSequence(0),
	})
	internal := provider.(*illustrationProvider)

	request := IllustrationRequest{Kind: "sign", AccountID: 401}
	if _, err := provider.Illustration(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	// The background top-up reaches the slow source and blocks there.
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("the refill never probed the second source")
	}

	done := make(chan struct{})
	go func() {
		internal.Close()
		internal.waitRefills()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not stop the background refill")
	}
	if hits.Load() > 2 {
		t.Fatalf("the refill kept downloading after Close: hits = %d", hits.Load())
	}
}

// TestIllustrationLocalCacheExpiryReclaimsSharedBudget is the review's local
// snapshot case: twenty configured paths (with expired snapshots) must not stay
// resident after their TTL, and a new path must not inherit the whole budget.
func TestIllustrationLocalCacheExpiryReclaimsSharedBudget(t *testing.T) {
	clock := &illustrationClock{now: time.Date(2026, 11, 18, 9, 0, 0, 0, time.Local)}
	cache := newIllustrationLocalCache(clock.Now, nil)
	for i := 0; i < 12; i++ {
		dir := t.TempDir()
		name := filepath.Join(dir, "card.png")
		if err := os.WriteFile(name, illustrationPNG(t, 12, 12, color.RGBA{R: uint8(i * 10), A: 255}), 0o644); err != nil {
			t.Fatal(err)
		}
		if images := cache.images(context.Background(), []string{dir}); len(images) != 1 {
			t.Fatalf("path %d returned %d images", i, len(images))
		}
	}
	paths, _ := cache.size()
	if paths > illustrationLocalCachePaths {
		t.Fatalf("local cache paths = %d, want at most %d", paths, illustrationLocalCachePaths)
	}
	clock.Advance(illustrationLocalTTL + time.Minute)
	fresh := t.TempDir()
	if err := os.WriteFile(filepath.Join(fresh, "fresh.png"), illustrationPNG(t, 12, 12, color.RGBA{B: 200, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}
	if images := cache.images(context.Background(), []string{fresh}); len(images) != 1 {
		t.Fatal("the fresh path did not load")
	}
	paths, bytes := cache.size()
	if paths != 1 {
		t.Fatalf("local cache paths = %d after expiry, want 1 (expired snapshots must be reclaimed)", paths)
	}
	if bytes > illustrationLocalCacheBytes {
		t.Fatalf("local cache bytes = %d, want at most %d", bytes, illustrationLocalCacheBytes)
	}
}

// TestIllustrationLocalCacheHonoursTotalBudget proves the shared byte budget is
// enforced across paths, not only inside one directory.
func TestIllustrationLocalCacheHonoursTotalBudget(t *testing.T) {
	clock := &illustrationClock{now: time.Date(2026, 11, 18, 9, 0, 0, 0, time.Local)}
	cache := newIllustrationLocalCache(clock.Now, nil)
	image := Illustration{Data: illustrationPNG(t, 9, 9, color.RGBA{R: 40, A: 255}), MIME: "image/png", Source: "local"}
	cache.maxEntries = 8
	cache.maxBytes = int64(3 * len(image.Data))
	for i := 0; i < 6; i++ {
		cache.store(fmt.Sprintf("path-%d", i), []Illustration{image})
	}
	paths, bytes := cache.size()
	if bytes > cache.maxBytes {
		t.Fatalf("local cache bytes = %d over budget %d", bytes, cache.maxBytes)
	}
	if paths != 3 {
		t.Fatalf("local cache paths = %d, want 3 (three snapshots fit the byte budget)", paths)
	}
}

// TestIllustrationCacheKeepsPrivateProvenance proves cached bytes carry where
// they came from: a picture fetched over a private peer is invisible to a
// public-only policy even on a warm hit.
func TestIllustrationCacheKeepsPrivateProvenance(t *testing.T) {
	clock := &illustrationClock{now: time.Date(2026, 11, 18, 9, 0, 0, 0, time.Local)}
	cache := newIllustrationCache(clock.Now)
	cache.add(Illustration{Data: illustrationPNG(t, 16, 16, color.RGBA{G: 120, A: 255}), MIME: "image/png", privateOnly: true}, "s")
	allowed := map[string]bool{"s": true}
	if _, ok := cache.randomSource(clock.Now(), illustrationSequence(0), allowed, false); ok {
		t.Fatal("a private-only picture was served to a public-only policy")
	}
	if _, ok := cache.randomSource(clock.Now(), illustrationSequence(0), allowed, true); !ok {
		t.Fatal("the private-enabled policy lost its cached picture")
	}
}

// TestIllustrationCacheSharesContentWithoutLosingSources is the review's
// content-dedup case: two accounts whose sources return identical bytes must
// both keep working from one cached copy instead of overwriting each other's
// source ownership.
func TestIllustrationCacheSharesContentWithoutLosingSources(t *testing.T) {
	var hits atomic.Int32
	shared := illustrationPNG(t, 50, 25, color.RGBA{R: 10, G: 180, B: 120, A: 255})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(shared)
	}))
	defer server.Close()

	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(accountID, _ int64) sdk.ConfigView {
			switch accountID {
			case 311:
				return illustrationView(t, map[string]any{"remote_enabled": true, "allow_private_hosts": true, "sources": []string{server.URL + "/a.png"}})
			case 312:
				return illustrationView(t, map[string]any{"remote_enabled": true, "allow_private_hosts": true, "sources": []string{server.URL + "/b.png"}})
			default:
				return nil
			}
		},
	})
	defer provider.(*illustrationProvider).Close()

	for _, account := range []int64{311, 312, 311, 312} {
		image, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "sign", AccountID: account})
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(image.Data, shared) {
			t.Fatalf("account %d did not receive the shared picture (source %q)", account, image.Source)
		}
	}
	if hits.Load() != 2 {
		t.Fatalf("remote hits = %d, want 2 (one per source; the second account's merge must not evict the first)", hits.Load())
	}
}

// TestIllustrationCacheMetadataStaysBounded keeps the illustration cache's data,
// index and provenance inside their limits together.
func TestIllustrationCacheMetadataStaysBounded(t *testing.T) {
	clock := &illustrationClock{now: time.Date(2026, 11, 18, 9, 0, 0, 0, time.Local)}
	cache := newIllustrationCache(clock.Now)
	cache.maxEntries = 2
	cache.maxBytes = 1 << 20
	for i := 0; i < 6; i++ {
		image := Illustration{Data: illustrationPNG(t, 8, 8, color.RGBA{R: uint8(i * 30), A: 255}), MIME: "image/png"}
		for source := 0; source < 3; source++ {
			cache.add(image, fmt.Sprintf("source-%d", source))
		}
	}
	entries, bytes, index, sources := cache.metadata()
	if entries != 2 || index != 2 {
		t.Fatalf("entries=%d index=%d, want 2 and 2", entries, index)
	}
	if sources > entries*illustrationCacheSourceLimit {
		t.Fatalf("provenance entries = %d over the bound %d", sources, entries*illustrationCacheSourceLimit)
	}
	if bytes > cache.maxBytes {
		t.Fatalf("bytes = %d over budget %d", bytes, cache.maxBytes)
	}
}

// illustrationPeerConn reports a chosen peer address for a real loopback
// connection. It reproduces a public final hop without leaving the machine.
type illustrationPeerConn struct {
	net.Conn
	addr net.Addr
}

func (c illustrationPeerConn) RemoteAddr() net.Addr { return c.addr }

// TestIllustrationRedirectProvenanceKeepsAllHops is the 2026-11-18 review
// counterexample: a source that starts on a private host and redirects to a
// public one recorded only the final peer, so its bytes looked public and a
// public-only account could reuse them. Every hop's peer now decides the
// provenance of the whole download.
func TestIllustrationRedirectProvenanceKeepsAllHops(t *testing.T) {
	payload := illustrationPNG(t, 16, 16, color.RGBA{R: 123, A: 255})
	var originHits, targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(payload)
	}))
	defer target.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originHits.Add(1)
		http.Redirect(w, r, "http://public.test/image.png", http.StatusFound)
	}))
	defer origin.Close()

	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(account, _ int64) sdk.ConfigView {
			return illustrationView(t, map[string]any{
				"sources": []string{origin.URL + "/private-origin"}, "remote_enabled": true,
				"allow_private_hosts": account == 1,
			})
		},
		Default: illustrationDefaultFixture(t),
	})
	internal := provider.(*illustrationProvider)
	defer internal.Close()

	transport := internal.client.private.Transport.(*http.Transport)
	originalDial := transport.DialContext
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		if host != "public.test" {
			return originalDial(ctx, network, address)
		}
		conn, err := (&net.Dialer{}).DialContext(ctx, network, target.Listener.Addr().String())
		if err != nil {
			return nil, err
		}
		return illustrationPeerConn{Conn: conn, addr: &net.TCPAddr{IP: net.ParseIP("93.184.216.34"), Port: 80}}, nil
	}
	defer func() { transport.DialContext = originalDial }()

	first, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "sign", AccountID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if first.Source == "default" {
		t.Fatal("the private-enabled account could not load its redirect fixture")
	}
	if !first.privateOnly {
		t.Fatal("a private origin followed by a public redirect was recorded as public")
	}
	second, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "sign", AccountID: 2})
	if err != nil {
		t.Fatal(err)
	}
	if second.Source != "default" {
		t.Fatalf("public-only account reused a chain that began on a private peer: %q", second.Source)
	}
	if originHits.Load() != 1 || targetHits.Load() != 1 {
		t.Fatalf("origin hits=%d target hits=%d, want one download and no public-only request",
			originHits.Load(), targetHits.Load())
	}
}

// TestIllustrationSingleRandomURLRotatesWithinTTL is the review's "one URL pins
// one picture" case. A random-image endpoint may return a different PNG per
// request; the pool now targets three pictures even when only one source is
// configured, and the probe interval keeps the refill from downloading per
// command.
func TestIllustrationSingleRandomURLRotatesWithinTTL(t *testing.T) {
	var hits atomic.Int32
	fixtures := [][]byte{
		illustrationPNG(t, 16, 16, color.RGBA{R: 255, A: 255}),
		illustrationPNG(t, 16, 16, color.RGBA{G: 255, A: 255}),
		illustrationPNG(t, 16, 16, color.RGBA{B: 255, A: 255}),
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(fixtures[(hits.Add(1)-1)%int32(len(fixtures))])
	}))
	defer server.Close()

	clock := &illustrationClock{now: time.Unix(1, 0)}
	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return illustrationView(t, map[string]any{
				"remote_enabled": true, "allow_private_hosts": true,
				"sources": []string{server.URL + "/random.php"},
			})
		},
		Now: clock.Now, RandIntn: illustrationSequence(0, 1, 2),
	})
	internal := provider.(*illustrationProvider)
	defer internal.Close()

	seen := map[string]bool{}
	request := IllustrationRequest{Kind: "sign", AccountID: 1}
	for i := 0; i < 15; i++ {
		image, err := provider.Illustration(context.Background(), request)
		if err != nil || image.Source == "builtin" {
			t.Fatalf("selection %d did not use the random source: builtin=%t err=%v", i, image.Source == "builtin", err)
		}
		if !seen[illustrationKey(image.Data)] {
			seen[illustrationKey(image.Data)] = true
		}
		internal.waitRefills()
		clock.Advance(30 * time.Second)
	}
	if len(seen) != illustrationRemotePoolTarget {
		t.Fatalf("distinct pictures in 9m20s = %d, want %d", len(seen), illustrationRemotePoolTarget)
	}
	if hits.Load() != int32(illustrationRemotePoolTarget) {
		t.Fatalf("HTTP requests = %d, want one per pooled picture (%d)", hits.Load(), illustrationRemotePoolTarget)
	}
	entries, bytes, index, _ := internal.cache.metadata()
	usable := internal.cache.usableCount(clock.Now(), illustrationAllowedSources([]string{server.URL + "/random.php"}), true)
	if entries != illustrationRemotePoolTarget || index != illustrationRemotePoolTarget || usable != illustrationRemotePoolTarget || bytes == 0 {
		t.Fatalf("after rotation: entries=%d index=%d usable=%d bytes=%d, want a full pool", entries, index, usable, bytes)
	}

	// A full pool keeps serving without touching the endpoint again.
	for i := 0; i < 5; i++ {
		if _, err := provider.Illustration(context.Background(), request); err != nil {
			t.Fatal(err)
		}
	}
	internal.waitRefills()
	if hits.Load() != int32(illustrationRemotePoolTarget) {
		t.Fatalf("warm pool still downloaded: HTTP requests = %d", hits.Load())
	}
}

// TestIllustrationFailureBackoffDoesNotCrossPolicy is the second review
// counterexample: a public-only account's blocked dial of a loopback source
// created a shared backoff that made the account which explicitly allowed the
// source fall back to the built-in picture.
func TestIllustrationFailureBackoffDoesNotCrossPolicy(t *testing.T) {
	var hits atomic.Int32
	fixture := illustrationPNG(t, 16, 16, color.RGBA{R: 255, A: 255})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(fixture)
	}))
	defer server.Close()

	clock := &illustrationClock{now: time.Unix(1, 0)}
	strict := illustrationView(t, map[string]any{"remote_enabled": true, "sources": []string{server.URL}})
	permitted := illustrationView(t, map[string]any{"remote_enabled": true, "allow_private_hosts": true, "sources": []string{server.URL}})
	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(account, _ int64) sdk.ConfigView {
			if account == 2 {
				return permitted
			}
			return strict
		},
		Now:     clock.Now,
		Default: illustrationDefaultFixture(t),
	})
	internal := provider.(*illustrationProvider)
	defer internal.Close()

	get := func(account int64) Illustration {
		t.Helper()
		image, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "sign", AccountID: account})
		if err != nil {
			t.Fatal(err)
		}
		return image
	}
	if first := get(1); first.Source != "default" || hits.Load() != 0 {
		t.Fatal("the public-only policy unexpectedly reached a loopback source")
	}
	if second := get(2); second.Source == "default" || hits.Load() != 1 {
		t.Fatalf("the permitted account inherited another policy's backoff: source=%q hits=%d",
			second.Source, hits.Load())
	}
	clock.Advance(31 * time.Second)
	if later := get(2); later.Source == "default" || hits.Load() != 1 {
		t.Fatalf("the warm cache did not serve the permitted account: source=%q hits=%d", later.Source, hits.Load())
	}
}

// TestIllustrationActiveMetadataStaysBounded proves both metadata tables have a
// live-entry cap, not only expiry-based pruning. The review created 1000
// distinct keys at one instant and the probe map kept all of them.
func TestIllustrationActiveMetadataStaysBounded(t *testing.T) {
	now := func() time.Time { return time.Unix(1, 0) }
	probes := newIllustrationAttempts(now)
	failures := newIllustrationBackoff(now)
	for i := 0; i < 2*illustrationAttemptLimit; i++ {
		key := fmt.Sprintf("source-%d", i)
		probes.mark(key)
		failures.fail(key)
	}
	if probes.size() > probes.limit || probes.size() > illustrationAttemptLimit {
		t.Fatalf("probe entries = %d over limit %d", probes.size(), probes.limit)
	}
	if failures.size() > illustrationFailureLimit {
		t.Fatalf("failure entries = %d over limit %d", failures.size(), illustrationFailureLimit)
	}
	// Existing keys still refresh their timestamp instead of evicting another
	// entry just because the map is full.
	probes.mark("source-0")
	failures.fail("source-0")
	if probes.size() > probes.limit || failures.size() > illustrationFailureLimit {
		t.Fatal("refreshing a live key exceeded the metadata caps")
	}
}

// TestIllustrationRefillRespectsProbeInterval covers the unified probe key: the
// foreground read and the background refill must agree on the record, otherwise
// a failed source is probed again immediately. It also keeps the policy
// boundary: this source set is used by one account, so the interval applies.
func TestIllustrationRefillRespectsProbeInterval(t *testing.T) {
	var failures atomic.Int32
	fixture := illustrationPNG(t, 16, 16, color.RGBA{B: 255, A: 255})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/unavailable" {
			failures.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(fixture)
	}))
	defer server.Close()

	clock := &illustrationClock{now: time.Unix(1, 0)}
	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return illustrationView(t, map[string]any{
				"remote_enabled": true, "allow_private_hosts": true,
				"sources": []string{server.URL + "/good", server.URL + "/unavailable"},
			})
		},
		Now: clock.Now, RandIntn: illustrationSequence(0),
	})
	internal := provider.(*illustrationProvider)
	defer internal.Close()

	get := func() {
		t.Helper()
		image, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "sign", AccountID: 1})
		if err != nil || image.Source == "builtin" {
			t.Fatalf("first source should be usable: builtin=%t err=%v", image.Source == "builtin", err)
		}
		internal.waitRefills()
	}
	get()
	if failures.Load() != 1 {
		t.Fatalf("initial background probe count = %d, want 1", failures.Load())
	}
	clock.Advance(31 * time.Second)
	get()
	if failures.Load() != 1 {
		t.Fatalf("failed source probed %d times within 31s; refill interval is %s", failures.Load(), illustrationRefillInterval)
	}
}

// TestIllustrationPublicProvenanceIsReused keeps the legitimate path open: a
// picture that really arrived over a public peer is cached and reused by
// another public-only account without a second request.
func TestIllustrationPublicProvenanceIsReused(t *testing.T) {
	var hits atomic.Int32
	fixture := illustrationPNG(t, 24, 12, color.RGBA{R: 40, G: 160, A: 255})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(fixture)
	}))
	defer server.Close()

	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return illustrationView(t, map[string]any{
				"remote_enabled": true, "sources": []string{"http://public.test/card.png"},
			})
		},
	})
	internal := provider.(*illustrationProvider)
	defer internal.Close()
	transport := internal.client.public.Transport.(*http.Transport)
	originalDial := transport.DialContext
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		if host != "public.test" {
			return originalDial(ctx, network, address)
		}
		conn, err := (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
		if err != nil {
			return nil, err
		}
		return illustrationPeerConn{Conn: conn, addr: &net.TCPAddr{IP: net.ParseIP("93.184.216.34"), Port: 80}}, nil
	}
	defer func() { transport.DialContext = originalDial }()

	first, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "sign", AccountID: 1})
	if err != nil || first.Source == "builtin" {
		t.Fatalf("public fixture failed: builtin=%t err=%v", first.Source == "builtin", err)
	}
	if first.privateOnly {
		t.Fatal("a public peer was recorded as private")
	}
	second, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "sign", AccountID: 2})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first.Data, second.Data) {
		t.Fatal("the second public-only account did not reuse the cached public bytes")
	}
	if hits.Load() != 1 {
		t.Fatalf("public reuse downloaded %d times, want 1", hits.Load())
	}
}

// illustrationGateTransport holds a response between the transport and the
// body reader. It lets a test distinguish three events that used to be blurred
// together: caller cancellation, the download itself finishing, and the refill
// goroutine exiting.
type illustrationGateTransport struct {
	base     http.RoundTripper
	started  chan struct{}
	release  chan struct{}
	finished chan struct{}
	once     sync.Once
}

func (t *illustrationGateTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := t.base.RoundTrip(request)
	if request.URL.Path != "/slow.png" {
		return response, err
	}
	t.once.Do(func() { close(t.started) })
	<-t.release
	close(t.finished)
	return response, err
}

// TestIllustrationCloseWaitsForRefillExit checks ownership: Close cancels the
// provider, then waits until the refill goroutine has actually returned. The
// three events are observed separately: the provider context is cancelled, the
// refill goroutine exits and Close returns, and only later the blocked
// transport call finishes. Close does not claim to wait for a transport that
// ignores context cancellation; it owns the refill worker, and the test must
// not blur that with waitRefills or an extra sleep.
func TestIllustrationCloseWaitsForRefillExit(t *testing.T) {
	fixture := illustrationPNG(t, 20, 20, color.RGBA{R: 120, G: 40, B: 200, A: 255})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow.png" {
			w.Header().Set("Content-Type", "image/png")
			w.WriteHeader(http.StatusOK)
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(fixture)
	}))
	defer server.Close()

	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return illustrationView(t, map[string]any{
				"remote_enabled": true, "allow_private_hosts": true,
				"sources": []string{server.URL + "/fast.png", server.URL + "/slow.png"},
			})
		},
		RandIntn: illustrationSequence(0),
	})
	internal := provider.(*illustrationProvider)

	gate := &illustrationGateTransport{
		base:     internal.client.private.Transport,
		started:  make(chan struct{}),
		release:  make(chan struct{}),
		finished: make(chan struct{}),
	}
	internal.client.private.Transport = gate

	if _, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "sign", AccountID: 1}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gate.started:
	case <-time.After(2 * time.Second):
		t.Fatal("the refill never reached the slow source")
	}

	closed := make(chan struct{})
	go func() {
		_ = internal.Close()
		close(closed)
	}()
	deadline := time.Now().Add(time.Second)
	for internal.bgCtx.Err() == nil {
		if time.Now().After(deadline) {
			t.Fatal("Close did not cancel the provider context")
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not join the refill goroutine")
	}
	// Close has returned, but the transport call it cancelled is still
	// blocked: refill exit and download completion are different events.
	select {
	case <-gate.finished:
		t.Fatal("the download finished before Close returned; events are not distinguishable")
	default:
	}
	internal.refillMu.Lock()
	refilling := internal.refilling
	exit := internal.refillExit
	internal.refillMu.Unlock()
	if refilling || exit != nil {
		t.Fatal("Close returned while the refill goroutine was still registered")
	}
	// No waitRefills here: the exit channel above is the proof.

	close(gate.release)
	select {
	case <-gate.finished:
	case <-time.After(2 * time.Second):
		t.Fatal("the released transport never finished")
	}
	// A second Close must also be synchronous; it observes closeDone.
	if err := internal.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestIllustrationRemoteModeServesLocalWithoutBlockingAndLocalModeStaysOffline(t *testing.T) {
	dir := t.TempDir()
	localBytes := illustrationPNG(t, 48, 32, color.RGBA{G: 160, A: 255})
	if err := os.WriteFile(filepath.Join(dir, "local.png"), localBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	picture := illustrationPNG(t, 400, 220, color.RGBA{R: 180, G: 80, B: 40, A: 255})
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		hits.Add(1)
		writer.Header().Set("Content-Type", "image/png")
		_, _ = writer.Write(picture)
	}))
	defer server.Close()

	remote := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return illustrationView(t, map[string]any{
				"remote_illustration_enabled": true,
				"allow_private_hosts":         true,
				"illustration_urls":           []string{server.URL + "/random.png"},
				"illustration_dir":            dir,
			})
		},
	})
	t.Cleanup(func() {
		if err := remote.(interface{ Close() error }).Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	started := time.Now()
	image, err := remote.Illustration(context.Background(), IllustrationRequest{Kind: "sign", AccountID: 1})
	if err != nil {
		t.Fatal(err)
	}
	// The remote-first mode serves the local gallery first: the request must not
	// wait for the live endpoint, which now only fills the detached batch.
	if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
		t.Fatalf("remote-first blocked on the remote source for %s", elapsed)
	}
	if image.Source != "local" || image.MIME != "image/png" {
		t.Fatalf("remote-first = %q/%q", image.MIME, image.Source)
	}
	internal := remote.(*illustrationProvider)
	internal.waitBatchRefresh()
	if hits.Load() == 0 {
		t.Fatal("the detached batch refresh never probed the remote source")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	batchFound := false
	for _, entry := range entries {
		if entry.IsDir() && entry.Name() == illustrationRemoteBatchDirName {
			batchFound = true
		}
	}
	if !batchFound {
		t.Fatal("remote batch directory was not created under the gallery")
	}
	if current, err := os.ReadFile(filepath.Join(dir, "local.png")); err != nil || !bytes.Equal(current, localBytes) {
		t.Fatalf("the operator's local.png was modified: %v", err)
	}

	local := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return illustrationView(t, map[string]any{
				"remote_illustration_enabled": false,
				"allow_private_hosts":         true,
				"illustration_urls":           []string{server.URL + "/random.png"},
				"illustration_dir":            dir,
			})
		},
	})
	t.Cleanup(func() {
		if err := local.(interface{ Close() error }).Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	hitsBefore := hits.Load()
	offline, err := local.Illustration(context.Background(), IllustrationRequest{Kind: "sign", AccountID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if offline.Source != "local" || offline.MIME != "image/png" || hits.Load() != hitsBefore {
		t.Fatalf("local mode = %q/%q hits=%d want %d", offline.Source, offline.MIME, hits.Load(), hitsBefore)
	}
	// Hidden batch directories are not part of the generic gallery scan; a
	// disabled account must not see the remote bytes another policy fetched.
	if offline.ID == illustrationKey(picture) {
		t.Fatal("local mode served a remote-batch picture")
	}
}

func TestIllustrationRequestsDoNotWaitForBlockedRemoteBatch(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "local.png"), illustrationPNG(t, 64, 48, color.RGBA{B: 160, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}
	picture := illustrationPNG(t, 400, 220, color.RGBA{R: 30, G: 90, B: 150, A: 255})
	started := make(chan struct{})
	var startedOnce sync.Once
	release := make(chan struct{})
	var releaseOnce sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		startedOnce.Do(func() { close(started) })
		select {
		case <-request.Context().Done():
		case <-release:
		}
		writer.Header().Set("Content-Type", "image/png")
		_, _ = writer.Write(picture)
	}))
	defer server.Close()
	defer releaseOnce.Do(func() { close(release) })

	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return illustrationView(t, map[string]any{
				"remote_illustration_enabled": true,
				"allow_private_hosts":         true,
				"illustration_urls":           []string{server.URL + "/random.png"},
				"illustration_dir":            dir,
			})
		},
		LocalDir: dir,
	})
	internal := provider.(*illustrationProvider)
	defer func() { _ = internal.Close() }()

	// The first call starts the detached batch and must still return from the
	// local gallery immediately. The handler blocks far longer than a card
	// render, so any synchronous download would blow the assertion.
	startedAt := time.Now()
	image, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "help", AccountID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(startedAt); elapsed > 500*time.Millisecond {
		t.Fatalf("first call took %s while the remote batch was blocked", elapsed)
	}
	if image.Source != "local" {
		t.Fatalf("first call source = %q", image.Source)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("the detached batch never reached the remote source")
	}
	for call := 0; call < 3; call++ {
		startedAt = time.Now()
		image, err = provider.Illustration(context.Background(), IllustrationRequest{Kind: "help", AccountID: 1})
		if err != nil || image.Source != "local" {
			t.Fatalf("call %d = %q, %v", call, image.Source, err)
		}
		if elapsed := time.Since(startedAt); elapsed > 500*time.Millisecond {
			t.Fatalf("call %d took %s while the remote batch was blocked", call, elapsed)
		}
	}
}

func TestIllustrationCloseCancelsBlockedBatchFetch(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "local.png"), illustrationPNG(t, 64, 48, color.RGBA{G: 120, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}
	picture := illustrationPNG(t, 320, 180, color.RGBA{R: 90, G: 30, B: 120, A: 255})
	started := make(chan struct{})
	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		once.Do(func() { close(started) })
		<-request.Context().Done()
		writer.Header().Set("Content-Type", "image/png")
		_, _ = writer.Write(picture)
	}))
	defer server.Close()

	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return illustrationView(t, map[string]any{
				"remote_illustration_enabled": true,
				"allow_private_hosts":         true,
				"illustration_urls":           []string{server.URL + "/random.png"},
				"illustration_dir":            dir,
			})
		},
		LocalDir: dir,
	})
	internal := provider.(*illustrationProvider)
	if _, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "help", AccountID: 1}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("the batch never started its blocked download")
	}
	closed := make(chan struct{})
	go func() {
		_ = internal.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not cancel and join the blocked batch worker")
	}
	internal.batchMu.Lock()
	busy := internal.batchBusy
	exit := internal.batchExit
	internal.batchMu.Unlock()
	if busy || exit != nil {
		t.Fatalf("Close returned with batchBusy=%v batchExit=%v", busy, exit)
	}
	select {
	case <-internal.closeDone:
	default:
		t.Fatal("Close did not close closeDone")
	}
	if err := internal.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestIllustrationBatchRotatesEveryIntervalAndSurvivesFailures(t *testing.T) {
	dir := t.TempDir()
	manual := make(map[string][]byte)
	for index := 1; index <= 8; index++ {
		name := fmt.Sprintf("%02d.webp", index)
		data := illustrationPNG(t, 40+index, 30+index, color.RGBA{R: uint8(index * 20), G: 40, B: 80, A: 255})
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
		manual[name] = data
	}
	pictures := make([][]byte, 12)
	for index := range pictures {
		pictures[index] = illustrationPNG(t, 300, 200, color.RGBA{
			R: uint8(10 + index*15), G: uint8(80 + index), B: uint8(200 - index*10), A: 255,
		})
	}
	var hits atomic.Int32
	var attempts atomic.Int32
	var failing atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		attempts.Add(1)
		if failing.Load() {
			http.Error(writer, "down", http.StatusServiceUnavailable)
			return
		}
		hit := int(hits.Add(1))
		writer.Header().Set("Content-Type", "image/png")
		_, _ = writer.Write(pictures[(hit-1)%len(pictures)])
	}))
	defer server.Close()

	clock := &illustrationClock{now: time.Date(2026, 12, 3, 10, 0, 0, 0, time.Local)}
	settings := map[string]any{
		"remote_illustration_enabled": true,
		"allow_private_hosts":         true,
		"illustration_urls":           []string{server.URL + "/random.png"},
		"illustration_dir":            dir,
	}
	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView { return illustrationView(t, settings) },
		LocalDir:  dir,
		Now:       clock.Now,
	})
	internal := provider.(*illustrationProvider)
	defer func() { _ = internal.Close() }()

	image, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "help", AccountID: 1})
	if err != nil || image.Source != "local" {
		t.Fatalf("first = %q, %v", image.Source, err)
	}
	internal.waitBatchRefresh()
	bucket, ok := internal.batchBucket(illustrationSettingsFrom(illustrationView(t, settings)))
	if !ok {
		t.Fatal("no batch bucket for the remote-first settings")
	}
	first, err := readIllustrationBatchManifest(bucket)
	if err != nil || first == nil {
		t.Fatalf("first manifest = %+v, %v", first, err)
	}
	if len(first.Files) != illustrationRemoteBatchTarget {
		t.Fatalf("first batch files = %d, want %d", len(first.Files), illustrationRemoteBatchTarget)
	}
	if hits.Load() < int32(illustrationRemoteBatchTarget) {
		t.Fatalf("first batch downloads = %d", hits.Load())
	}
	assertIllustrationManualGallery(t, dir, manual)

	// 47h later the 48h slot is not due: no request reaches the endpoint.
	hitsBefore := hits.Load()
	clock.Advance(47 * time.Hour)
	if _, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "help", AccountID: 1}); err != nil {
		t.Fatal(err)
	}
	internal.waitBatchRefresh()
	if hits.Load() != hitsBefore {
		t.Fatalf("batch refreshed before the interval: hits %d -> %d", hitsBefore, hits.Load())
	}

	// Crossing the interval starts a new batch and atomically replaces the old
	// one; the gallery stays untouched.
	clock.Advance(time.Hour + time.Minute)
	if _, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "help", AccountID: 1}); err != nil {
		t.Fatal(err)
	}
	internal.waitBatchRefresh()
	second, err := readIllustrationBatchManifest(bucket)
	if err != nil || second == nil {
		t.Fatalf("second manifest = %+v, %v", second, err)
	}
	if second.Batch == first.Batch || !second.Updated.After(first.Updated) {
		t.Fatalf("second batch = %q updated=%s, first = %q updated=%s", second.Batch, second.Updated, first.Batch, first.Updated)
	}
	if _, err := os.Stat(filepath.Join(bucket, first.Batch)); !os.IsNotExist(err) {
		t.Fatalf("old batch directory still exists: %v", err)
	}
	assertIllustrationManualGallery(t, dir, manual)

	// A fully failing remote keeps the previous batch live and intact.
	failing.Store(true)
	hitsBefore = hits.Load()
	attemptsBefore := attempts.Load()
	clock.Advance(48*time.Hour + time.Minute)
	if _, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "help", AccountID: 1}); err != nil {
		t.Fatal(err)
	}
	internal.waitBatchRefresh()
	third, err := readIllustrationBatchManifest(bucket)
	if err != nil || third == nil {
		t.Fatalf("third manifest = %+v, %v", third, err)
	}
	if third.Batch != second.Batch || !third.Updated.Equal(second.Updated) {
		t.Fatalf("failed refresh replaced the live batch: %+v", third)
	}
	if attempts.Load() == attemptsBefore {
		t.Fatal("failed refresh never attempted the remote source")
	}
	if hits.Load() != hitsBefore {
		t.Fatalf("failing source produced accepted pictures: hits %d -> %d", hitsBefore, hits.Load())
	}
	for _, name := range third.Files {
		if _, err := os.Stat(filepath.Join(bucket, third.Batch, name)); err != nil {
			t.Fatalf("live batch file %q missing after failure: %v", name, err)
		}
	}
	assertIllustrationManualGallery(t, dir, manual)
}

func assertIllustrationManualGallery(t *testing.T, dir string, manual map[string][]byte) {
	t.Helper()
	for name, want := range manual {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("manual picture %q missing: %v", name, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("manual picture %q was modified", name)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	visible := 0
	for _, entry := range entries {
		if !entry.IsDir() && illustrationLocalImageExtension(entry.Name()) {
			visible++
		}
	}
	if visible != len(manual) {
		t.Fatalf("gallery has %d pictures, want %d", visible, len(manual))
	}
}

func TestIllustrationBatchPoliciesOwnSeparateBuckets(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "local.png"), illustrationPNG(t, 40, 32, color.RGBA{R: 200, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}
	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView { return illustrationView(t, map[string]any{}) },
		LocalDir:  dir,
	})
	internal := provider.(*illustrationProvider)
	defer func() { _ = internal.Close() }()

	publicSettings := illustrationSettings{
		RemoteEnabled: true, RemoteFirst: true,
		RemoteSources: []string{"https://example.invalid/a.png"},
	}
	privateSettings := publicSettings
	privateSettings.AllowPrivate = true
	otherSettings := publicSettings
	otherSettings.RemoteSources = []string{"https://example.invalid/b.png"}

	publicBucket, ok := internal.batchBucket(publicSettings)
	if !ok {
		t.Fatal("public bucket missing")
	}
	privateBucket, ok := internal.batchBucket(privateSettings)
	if !ok {
		t.Fatal("private bucket missing")
	}
	otherBucket, ok := internal.batchBucket(otherSettings)
	if !ok {
		t.Fatal("other bucket missing")
	}
	if publicBucket == privateBucket || publicBucket == otherBucket || privateBucket == otherBucket {
		t.Fatalf("buckets collide: %q %q %q", publicBucket, privateBucket, otherBucket)
	}

	// A batch written into the private bucket is invisible to the public
	// settings and to the generic gallery scan.
	batchDir := filepath.Join(privateBucket, "batch-1")
	if err := os.MkdirAll(batchDir, 0o700); err != nil {
		t.Fatal(err)
	}
	privatePicture := illustrationPNG(t, 60, 40, color.RGBA{G: 220, A: 255})
	if err := os.WriteFile(filepath.Join(batchDir, "001.jpg"), privatePicture, 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := illustrationBatchManifest{
		Version: illustrationRemoteBatchVersion, Policy: filepath.Base(privateBucket),
		Updated: time.Now(), Batch: "batch-1", Files: []string{"001.jpg"},
	}
	encoded, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeIllustrationBatchManifest(privateBucket, encoded); err != nil {
		t.Fatal(err)
	}
	if images := internal.batchImages(context.Background(), privateBucket); len(images) != 1 {
		t.Fatalf("private batch images = %d, want 1", len(images))
	}
	if images := internal.batchImages(context.Background(), publicBucket); len(images) != 0 {
		t.Fatalf("public bucket saw %d private batch images", len(images))
	}
	gallery, err := loadIllustrationPath(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(gallery) != 1 || gallery[0].ID == illustrationKey(privatePicture) {
		t.Fatalf("generic gallery scan leaked the hidden batch: %d images", len(gallery))
	}
}

func TestIllustrationBatchIntervalClampsAndParses(t *testing.T) {
	if got := normalizeIllustrationBatchInterval(0); got != illustrationRemoteBatchInterval {
		t.Fatalf("zero interval = %s", got)
	}
	if got := normalizeIllustrationBatchInterval(5 * time.Minute); got != illustrationRemoteBatchMinInterval {
		t.Fatalf("short interval = %s", got)
	}
	if got := normalizeIllustrationBatchInterval(60 * 24 * time.Hour); got != illustrationRemoteBatchMaxInterval {
		t.Fatalf("long interval = %s", got)
	}
	if got := normalizeIllustrationBatchInterval(48 * time.Hour); got != 48*time.Hour {
		t.Fatalf("valid interval = %s", got)
	}
	if got := illustrationBatchInterval(json.RawMessage(`"36h"`)); got != 36*time.Hour {
		t.Fatalf("duration string = %s", got)
	}
	if got := illustrationBatchInterval(json.RawMessage(`7200`)); got != 2*time.Hour {
		t.Fatalf("seconds number = %s", got)
	}
	if got := illustrationBatchInterval(json.RawMessage(`"7200"`)); got != 2*time.Hour {
		t.Fatalf("seconds string = %s", got)
	}
	if got := illustrationBatchInterval(json.RawMessage(`"nonsense"`)); got != 0 {
		t.Fatalf("invalid duration = %s", got)
	}
}

func TestIllustrationEmptyLibraryHasNoSelfDrawnFallback(t *testing.T) {
	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor:              func(int64, int64) sdk.ConfigView { return illustrationView(t, map[string]any{}) },
		DisableDefaultLocalDir: true,
	})
	t.Cleanup(func() {
		if err := provider.(interface{ Close() error }).Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	image, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "sign", AccountID: 11, GroupID: 12, UserID: 13})
	if !errors.Is(err, errIllustrationUnavailable) {
		t.Fatalf("empty library error = %v, want %v", err, errIllustrationUnavailable)
	}
	if image.DataURI() != "" {
		t.Fatal("empty library produced a non-empty data URI")
	}
}

func TestIllustrationRemoteURLsUsePluginkitAndFallBack(t *testing.T) {
	picture := illustrationPNG(t, 400, 220, color.RGBA{R: 70, G: 160, B: 210, A: 255})
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		writer.Header().Set("Content-Type", "image/png")
		_, _ = writer.Write(picture)
	}))
	defer server.Close()
	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return illustrationView(t, map[string]any{
				"remote_illustration_enabled": true,
				"allow_private_hosts":         true,
				"illustration_urls":           []string{server.URL + "/random.png"},
			})
		},
		DisableDefaultLocalDir: true,
	})
	t.Cleanup(func() {
		if err := provider.(interface{ Close() error }).Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	image, err := provider.Illustration(context.Background(), IllustrationRequest{Kind: "sign", AccountID: 1, GroupID: 2})
	if err != nil {
		t.Fatal(err)
	}
	if image.MIME != "image/jpeg" || len(image.Data) < 2 || image.Data[0] != 0xff || image.Data[1] != 0xd8 {
		t.Fatalf("pluginkit remote = %q %x", image.MIME, image.Data[:min(len(image.Data), 4)])
	}
	if requests.Load() == 0 {
		t.Fatal("remote source was never requested")
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "local.png"), illustrationPNG(t, 320, 180, color.RGBA{R: 220, G: 120, B: 160, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}
	failing := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		http.Error(writer, "down", http.StatusServiceUnavailable)
	}))
	defer failing.Close()
	fallbackProvider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return illustrationView(t, map[string]any{
				"remote_illustration_enabled": true,
				"allow_private_hosts":         true,
				"illustration_urls":           []string{failing.URL + "/random.png"},
				"illustration_dir":            dir,
			})
		},
	})
	t.Cleanup(func() {
		if err := fallbackProvider.(interface{ Close() error }).Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	fallback, err := fallbackProvider.Illustration(context.Background(), IllustrationRequest{Kind: "sign", AccountID: 1, GroupID: 2})
	if err != nil {
		t.Fatal(err)
	}
	if fallback.Source != "local" || len(fallback.Data) == 0 {
		t.Fatalf("remote failure fallback = %q", fallback.Source)
	}
}

func TestIllustrationLocalDirectoryRotatesAndLoadsWebP(t *testing.T) {
	dir := t.TempDir()
	for index, fill := range []color.RGBA{
		{R: 220, G: 120, B: 160, A: 255},
		{R: 90, G: 170, B: 220, A: 255},
		{R: 120, G: 210, B: 150, A: 255},
	} {
		path := filepath.Join(dir, fmt.Sprintf("%c.png", 'a'+index))
		if err := os.WriteFile(path, illustrationPNG(t, 24+index, 16+index, fill), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// 8x8 solid-blue WebP fixture, same bytes used by pluginkit's decoder test.
	webpBytes, err := base64.StdEncoding.DecodeString("UklGRjYAAABXRUJQVlA4ICoAAADwAQCdASoIAAgAAgA0JaACdLoB+AAF9AAA2m/8zRMcx+1f/5BcsLriMAA=")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "d.webp"), webpBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return illustrationView(t, map[string]any{"illustration_dir": dir})
		},
		RandIntn: func(int) int { return 0 },
	})
	t.Cleanup(func() {
		if err := provider.(interface{ Close() error }).Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	store := newIllustrationMemoryStore()
	request := IllustrationRequest{Kind: "sign", AccountID: 7, GroupID: 8, UserID: 9, Store: store}
	first, err := provider.Illustration(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	second, err := provider.Illustration(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if first.Source != "local" || second.Source != "local" || first.ID == second.ID {
		t.Fatalf("local rotation = %q/%q ids %q/%q", first.Source, second.Source, first.ID, second.ID)
	}
	last, err := store.Get(context.Background(), illustrationLastKey(7, 9))
	if err != nil || string(last) != second.ID {
		t.Fatalf("rotation marker = %q, %v; second id %q", last, err, second.ID)
	}

	loaded, err := loadIllustrationFile(filepath.Join(dir, "d.webp"))
	if err != nil {
		t.Fatal(err)
	}
	if loaded.MIME != "image/webp" || loaded.Width != 8 || loaded.Height != 8 {
		t.Fatalf("webp = %q %dx%d", loaded.MIME, loaded.Width, loaded.Height)
	}
	uri, err := pluginkit.ImageDataURI(loaded.Data, 8)
	if err != nil || !strings.HasPrefix(uri, "data:image/jpeg;base64,") {
		t.Fatalf("webp to jpeg = %q, %v", uri, err)
	}
}
