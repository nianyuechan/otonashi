package logier_test

// perf_extended_test.go measures the two things the main baseline deliberately
// keeps out of its rows:
//
//   - help_first: a real first render with a fresh help plugin (and therefore a
//     cold per-plugin image cache) for each sample. help_normal/help_paginated
//     in perf_baseline_test.go are cache hits.
//   - illustration: a local httptest image source. Cold (fresh provider and
//     cache per sample), warm (one provider after a warm-up) and the number of
//     HTTP requests a simulated ten-command window makes while the bounded
//     pool refills.
//
// The illustration rows time only Illustration(). They do not include a card
// render or a sender call, so they are not an end-to-end sign latency. The
// source is loopback httptest, never a public image host.
//
//	LOGIER_PERF_EXTENDED_OUT=...\perf-extended.json
//	LOGIER_PERF_RENDER_URL=http://127.0.0.1:18081
//	LOGIER_PERF_SAMPLES=10 LOGIER_PERF_CONCURRENCY=1

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	renderclient "github.com/nianyuechan/otonashi/Otonashi/internal/render"
	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

type perfExtendedReport struct {
	GeneratedAt  string               `json:"generated_at"`
	Head         string               `json:"head"`
	Samples      int                  `json:"samples"`
	Concurrency  int                  `json:"concurrency"`
	GoVersion    string               `json:"go_version"`
	HelpFirst    perfSummary          `json:"help_first"`
	Illustration perfIllustrationRows `json:"illustration"`
	Notes        []string             `json:"notes"`
}

type perfIllustrationRows struct {
	Source string                    `json:"source"`
	Cold   perfIllustrationLatency   `json:"cold"`
	Warm   perfIllustrationLatency   `json:"warm"`
	Refill perfIllustrationRequested `json:"refill_window"`
}

type perfIllustrationLatency struct {
	LatencyMS     perfStats `json:"latency_ms"`
	HTTPRequests  int       `json:"http_requests"`
	DistinctPics  int       `json:"distinct_pictures"`
	WarmHTTPDelta int       `json:"warm_http_delta,omitempty"`
}

type perfIllustrationRequested struct {
	Commands      int `json:"commands"`
	WindowSeconds int `json:"window_seconds"`
	HTTPRequests  int `json:"http_requests"`
	DistinctPics  int `json:"distinct_pictures"`
}

type perfStaticView struct {
	values map[string]json.RawMessage
}

func (v perfStaticView) Revision() uint64 { return 1 }
func (v perfStaticView) Get(key string) (json.RawMessage, bool) {
	value, ok := v.values[key]
	return value, ok
}

func perfView(t *testing.T, values map[string]any) sdk.ConfigView {
	t.Helper()
	encoded := make(map[string]json.RawMessage, len(values))
	for key, value := range values {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		encoded[key] = raw
	}
	return perfStaticView{values: encoded}
}

type perfClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *perfClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *perfClock) Advance(delta time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(delta)
	c.mu.Unlock()
}

func TestLogierPerfExtended(t *testing.T) {
	outPath := os.Getenv("LOGIER_PERF_EXTENDED_OUT")
	if outPath == "" {
		t.Skip("set LOGIER_PERF_EXTENDED_OUT and LOGIER_PERF_RENDER_URL to run the extended measurements")
	}
	renderURL := os.Getenv("LOGIER_PERF_RENDER_URL")
	if renderURL == "" {
		t.Fatal("LOGIER_PERF_RENDER_URL must point at a running go-render instance")
	}
	samples := envIntOr("LOGIER_PERF_SAMPLES", 10)
	if concurrency := envIntOr("LOGIER_PERF_CONCURRENCY", 1); concurrency != 1 {
		t.Fatalf("LOGIER_PERF_CONCURRENCY = %d, extended measurements are single-flight only", concurrency)
	}

	client, err := renderclient.NewClient(renderclient.Options{URL: renderURL, Timeout: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	renderer := &perfRenderer{client: client}

	workDir, err := os.MkdirTemp("", "logier-perf-extended-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(workDir)
	backendPath := filepath.Join(workDir, "logier-perf-extended.db")
	backend, err := storage.Open(context.Background(), backendPath)
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	store := timedBackend{backend: backend, stats: &storeStats{}}
	sender := &perfSender{}

	report := perfExtendedReport{
		GeneratedAt: time.Now().Format(time.RFC3339),
		Head:        os.Getenv("LOGIER_PERF_HEAD"),
		Samples:     samples,
		Concurrency: 1,
		GoVersion:   runtime.Version(),
		Notes: []string{
			"help_first uses a fresh help plugin and per-plugin image cache for every sample; the first render of the menu is inside the timer.",
			"help_normal/help_paginated in perf_baseline_test.go are cache hits and must make zero renders.",
			"illustration cold uses a fresh provider and cache per sample; warm uses one provider after an untimed warm-up; refill_window advances a simulated clock by 30s between ten commands.",
			"illustration latency is Illustration() only, not a card render or a QQ upload; the source is a loopback httptest server.",
			"Small samples: median and p95 are indicators, not tail guarantees.",
		},
	}
	// Warm the browser and page pool before collecting the ten timed first-render samples.
	_ = runHelpFirst(t, 1, store, renderer, sender)
	report.HelpFirst = runHelpFirst(t, samples, store, renderer, sender)
	report.Illustration = runIllustrationPerf(t, samples)

	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("help_first: n=%d median=%.2fms p95=%.2fms; illustration cold median=%.3fms warm median=%.3fms refill_http=%d",
		report.HelpFirst.TotalMS.N, report.HelpFirst.TotalMS.Median, report.HelpFirst.TotalMS.P95,
		report.Illustration.Cold.LatencyMS.Median, report.Illustration.Warm.LatencyMS.Median,
		report.Illustration.Refill.HTTPRequests)
}

// runHelpFirst starts a fresh manager for every sample so the help plugin's
// image cache is cold at the timed HandleEvent. Start and Stop are outside the
// timer; exactly one handler is timed.
func runHelpFirst(t *testing.T, samples int, store timedBackend, renderer *perfRenderer, sender *perfSender) perfSummary {
	t.Helper()
	rows := make([]perfSample, 0, samples)
	for sample := 0; sample < samples; sample++ {
		registry, err := pluginconfig.New(map[string]pluginconfig.Layers{})
		if err != nil {
			t.Fatal(err)
		}
		logger := slog.New(slog.NewTextHandler(io.Discard, nil))
		manager := pluginmanager.NewWithOptions(sender, logger, pluginmanager.Options{
			Stores: store, Config: registry, Render: renderer,
		})
		plugin := logier.NewHelp(logier.HelpOptions{Catalog: perfHelpCatalog(false), Active: perfAvailability{}})
		if err := manager.Register(plugin); err != nil {
			t.Fatal(err)
		}
		if err := manager.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		renderer.reset()
		sender.reset()
		store.stats.reset()
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		start := time.Now()
		err = manager.HandleEvent(ctx, helpEventForSample(sample))
		total := float64(time.Since(start).Microseconds()) / 1000
		cancel()
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
		stopErr := manager.Stop(stopCtx)
		stopCancel()
		if err != nil {
			t.Fatalf("help_first sample %d: HandleEvent() error = %v", sample, err)
		}
		if stopErr != nil {
			t.Errorf("help_first sample %d: Stop() error = %v", sample, stopErr)
		}
		getMS, setMS, valueBytes := store.stats.snapshot()
		renderCalls, renderMillis, htmlBytes, imageBytes, fallbacks, _ := renderer.snapshot()
		sendCount, sendMS, payloads := sender.snapshot()
		if renderCalls != 1 {
			t.Errorf("help_first sample %d: one timed handler made %d renders, want 1", sample, renderCalls)
		}
		if sendCount == 0 {
			t.Errorf("help_first sample %d: a rendered card was not sent", sample)
		}
		row := perfSample{
			TotalMS:       total,
			StoreGetMS:    sumFloat(getMS),
			StoreSetMS:    sumFloat(setMS),
			RenderMS:      sumFloat(renderMillis),
			SendMS:        sumFloat(sendMS),
			RenderCalls:   renderCalls,
			FallbackCalls: fallbacks,
			ValueBytes:    valueBytes,
			TimedHandlers: 1,
		}
		if len(htmlBytes) > 0 {
			row.HTMLBytes = htmlBytes[len(htmlBytes)-1]
		}
		if len(imageBytes) > 0 {
			row.ImageBytes = imageBytes[len(imageBytes)-1]
		}
		if len(payloads) > 0 {
			row.PayloadBytes = payloads[len(payloads)-1]
		}
		rows = append(rows, row)
	}
	summary := perfSummary{
		Name: "help_first", Kind: "help_first", Samples: samples, Concurrency: 1, Rows: rows,
		TotalMS:      summarize(rows, func(row perfSample) float64 { return row.TotalMS }),
		StoreGetMS:   summarize(rows, func(row perfSample) float64 { return row.StoreGetMS }),
		StoreSetMS:   summarize(rows, func(row perfSample) float64 { return row.StoreSetMS }),
		RenderMS:     summarize(rows, func(row perfSample) float64 { return row.RenderMS }),
		SendMS:       summarize(rows, func(row perfSample) float64 { return row.SendMS }),
		HTMLBytes:    summarize(rows, func(row perfSample) float64 { return float64(row.HTMLBytes) }),
		ImageBytes:   summarize(rows, func(row perfSample) float64 { return float64(row.ImageBytes) }),
		PayloadBytes: summarize(rows, func(row perfSample) float64 { return float64(row.PayloadBytes) }),
	}
	for _, row := range rows {
		summary.RenderCalls += row.RenderCalls
		summary.Fallback += row.FallbackCalls
	}
	return summary
}

func runIllustrationPerf(t *testing.T, samples int) perfIllustrationRows {
	t.Helper()
	return perfIllustrationRows{
		Source: "loopback httptest /random.png (distinct PNG per request)",
		Cold:   measureIllustrationCold(t, samples),
		Warm:   measureIllustrationWarm(t, samples),
		Refill: measureIllustrationRefill(t),
	}
}

func measureIllustrationCold(t *testing.T, samples int) perfIllustrationLatency {
	t.Helper()
	server, hits, distinct := newPerfIllustrationServer()
	defer server.Close()
	view := perfView(t, map[string]any{
		"remote_enabled":      true,
		"allow_private_hosts": true,
		"sources":             []string{server.URL + "/random.png"},
	})
	var values []float64
	for sample := 0; sample < samples; sample++ {
		provider := logier.NewIllustrationProvider(logier.IllustrationOptions{
			ConfigFor: func(int64, int64) sdk.ConfigView { return view },
			Now:       func() time.Time { return time.Date(2026, 11, 17, 10, 0, 0, 0, time.Local) },
			RandIntn:  func(int) int { return 0 },
		})
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		start := time.Now()
		image, err := provider.Illustration(ctx, logier.IllustrationRequest{Kind: "sign", AccountID: 501, GroupID: 601})
		elapsed := float64(time.Since(start).Nanoseconds()) / 1e6
		cancel()
		if err != nil {
			t.Fatalf("cold sample %d: Illustration() error = %v", sample, err)
		}
		if len(image.Data) == 0 {
			t.Fatalf("cold sample %d: empty illustration", sample)
		}
		distinct.record(image.Data)
		values = append(values, elapsed)
		closeIllustrationProvider(t, provider)
	}
	stats := statsOf(values)
	return perfIllustrationLatency{LatencyMS: stats, HTTPRequests: int(hits.Load()), DistinctPics: distinct.count()}
}

func measureIllustrationWarm(t *testing.T, samples int) perfIllustrationLatency {
	t.Helper()
	server, hits, distinct := newPerfIllustrationServer()
	defer server.Close()
	view := perfView(t, map[string]any{
		"remote_enabled":      true,
		"allow_private_hosts": true,
		"sources":             []string{server.URL + "/random.png"},
	})
	provider := logier.NewIllustrationProvider(logier.IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView { return view },
		Now:       func() time.Time { return time.Date(2026, 11, 17, 10, 0, 0, 0, time.Local) },
		RandIntn:  func(int) int { return 0 },
	})
	defer closeIllustrationProvider(t, provider)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	image, err := provider.Illustration(ctx, logier.IllustrationRequest{Kind: "sign", AccountID: 501, GroupID: 601})
	cancel()
	if err != nil {
		t.Fatalf("warm-up Illustration() error = %v", err)
	}
	distinct.record(image.Data)
	before := waitHTTPStable(t, hits, 200*time.Millisecond)
	var values []float64
	for sample := 0; sample < samples; sample++ {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		start := time.Now()
		image, err := provider.Illustration(ctx, logier.IllustrationRequest{Kind: "sign", AccountID: 501, GroupID: 601})
		elapsed := float64(time.Since(start).Nanoseconds()) / 1e6
		cancel()
		if err != nil {
			t.Fatalf("warm sample %d: Illustration() error = %v", sample, err)
		}
		distinct.record(image.Data)
		values = append(values, elapsed)
	}
	after := int(hits.Load())
	stats := statsOf(values)
	return perfIllustrationLatency{
		LatencyMS: stats, HTTPRequests: after, DistinctPics: distinct.count(), WarmHTTPDelta: after - int(before),
	}
}

// measureIllustrationRefill advances a fake clock by 30 seconds between ten
// commands. The first command is a cold fetch, later ones are cache hits; the
// counts show whether the bounded pool was topped up in the background instead
// of downloading once per command.
func measureIllustrationRefill(t *testing.T) perfIllustrationRequested {
	t.Helper()
	server, hits, distinct := newPerfIllustrationServer()
	defer server.Close()
	clock := &perfClock{now: time.Date(2026, 11, 17, 10, 0, 0, 0, time.Local)}
	view := perfView(t, map[string]any{
		"remote_enabled":      true,
		"allow_private_hosts": true,
		"sources":             []string{server.URL + "/random.png"},
	})
	provider := logier.NewIllustrationProvider(logier.IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView { return view },
		Now:       clock.Now,
		RandIntn:  func(int) int { return 0 },
	})
	defer closeIllustrationProvider(t, provider)
	const commands = 10
	for i := 0; i < commands; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		image, err := provider.Illustration(ctx, logier.IllustrationRequest{Kind: "sign", AccountID: 501, GroupID: 601})
		cancel()
		if err != nil {
			t.Fatalf("refill command %d: Illustration() error = %v", i, err)
		}
		distinct.record(image.Data)
		// Let the detached refill finish before advancing the clock: this is a
		// request-count probe, not a latency sample.
		time.Sleep(200 * time.Millisecond)
		clock.Advance(30 * time.Second)
	}
	total := int(hits.Load())
	if total > 3 {
		t.Errorf("refill window made %d HTTP requests for ten commands, want at most the three-picture pool", total)
	}
	if distinct.count() != total {
		t.Errorf("refill window: distinct pictures = %d, HTTP requests = %d; the local source returns a distinct PNG per request", distinct.count(), total)
	}
	return perfIllustrationRequested{Commands: commands, WindowSeconds: 30 * (commands - 1), HTTPRequests: total, DistinctPics: distinct.count()}
}

type perfDistinctImages struct {
	mu     sync.Mutex
	hashes map[[32]byte]struct{}
}

func (d *perfDistinctImages) record(data []byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.hashes == nil {
		d.hashes = map[[32]byte]struct{}{}
	}
	d.hashes[sha256.Sum256(data)] = struct{}{}
}

func (d *perfDistinctImages) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.hashes)
}

func closeIllustrationProvider(t *testing.T, provider logier.IllustrationProvider) {
	t.Helper()
	if closer, ok := provider.(io.Closer); ok {
		if err := closer.Close(); err != nil {
			t.Errorf("IllustrationProvider.Close() error = %v", err)
		}
	}
}

func waitHTTPStable(t *testing.T, hits *atomic.Int32, quiet time.Duration) int32 {
	t.Helper()
	last := hits.Load()
	stableSince := time.Now()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		current := hits.Load()
		if current != last {
			last = current
			stableSince = time.Now()
			continue
		}
		if time.Since(stableSince) >= quiet {
			return current
		}
	}
	return last
}

func newPerfIllustrationServer() (*httptest.Server, *atomic.Int32, *perfDistinctImages) {
	pictures := [][]byte{
		perfIllustrationPNG(color.RGBA{R: 220, G: 90, B: 70, A: 255}),
		perfIllustrationPNG(color.RGBA{R: 70, G: 150, B: 210, A: 255}),
		perfIllustrationPNG(color.RGBA{R: 120, G: 190, B: 90, A: 255}),
	}
	hits := &atomic.Int32{}
	distinct := &perfDistinctImages{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/random.png" {
			http.NotFound(w, r)
			return
		}
		index := int(hits.Add(1)-1) % len(pictures)
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(pictures[index])
	}))
	return server, hits, distinct
}

func perfIllustrationPNG(fill color.RGBA) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			img.SetRGBA(x, y, fill)
		}
	}
	var buffer bytesBuffer
	if err := png.Encode(&buffer, img); err != nil {
		panic(fmt.Sprintf("encode perf illustration PNG: %v", err))
	}
	return append([]byte(nil), buffer.data...)
}

// bytesBuffer keeps the PNG encoder off a file and keeps this fixture free of
// an extra dependency.
type bytesBuffer struct{ data []byte }

func (b *bytesBuffer) Write(p []byte) (int, error) {
	b.data = append(b.data, p...)
	return len(p), nil
}
