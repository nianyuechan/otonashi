package logier_test

// perf_baseline_test.go is the repeatable measurement harness for the logier
// cards. It is skipped unless the operator points it at a running go-render
// instance and names a JSON output file:
//
//	LOGIER_PERF_OUT=...\baseline.json
//	LOGIER_PERF_RENDER_URL=http://127.0.0.1:18081
//	LOGIER_PERF_METRICS_URL=http://127.0.0.1:18081/metrics   (optional)
//	LOGIER_PERF_SAMPLES=10   LOGIER_PERF_CONCURRENCY=1
//
// Every sample runs the real plugin handler through the real dispatcher
// manager, a real render HTTP client, and a real renderer process. The fixture
// pins the clock, nickname, catalogue and material so two runs at different
// HEADs are comparable.
//
// The store is a real SQLite database in a per-run temporary directory
// (logier-perf.db), not the in-memory KVStore the 2026-11-17 report claimed.
// Rows from this harness therefore include real file-backed reads and writes.
// Switching back to an in-memory store would change what is measured, so it
// must become a new scenario name instead of being compared with these rows.
//
// One sample now times exactly one handler. State that a scenario needs before
// the measured command (for example the first check-in that makes the second
// one a repeat) runs in prepareSample, outside the timer, and each row records
// timed_handlers=1 together with the render calls that one handler made.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	renderclient "github.com/nianyuechan/otonashi/Otonashi/internal/render"
	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

const perfFixedDate = "2026-11-17"

type perfRenderer struct {
	client *renderclient.Client

	mu             sync.Mutex
	calls          int
	renderMillis   []float64
	htmlBytes      []int
	imageBytes     []int
	fallbackCalls  int
	lastRenderHTML string
	lastOptions    sdk.RenderOptions
}

func (r *perfRenderer) Render(ctx context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	start := time.Now()
	image, err := r.client.Render(ctx, renderclient.Request{
		HTML: request.HTML,
		Options: renderclient.RenderOptions{
			Width:             request.Options.Width,
			Height:            request.Options.Height,
			DeviceScaleFactor: request.Options.DeviceScaleFactor,
			WaitUntil:         request.Options.WaitUntil,
			WaitSelector:      request.Options.WaitSelector,
		},
	})
	r.record(start, request.HTML, request.Options, image.Data, false)
	if err != nil {
		return sdk.RenderImage{}, err
	}
	return sdk.RenderImage{Data: image.Data, Width: image.Width, Height: image.Height}, nil
}

func (r *perfRenderer) RenderWithFallback(ctx context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	start := time.Now()
	outcome := r.client.RenderWithFallback(ctx, renderclient.Request{
		HTML: request.HTML,
		Options: renderclient.RenderOptions{
			Width:             request.Options.Width,
			Height:            request.Options.Height,
			DeviceScaleFactor: request.Options.DeviceScaleFactor,
			WaitUntil:         request.Options.WaitUntil,
			WaitSelector:      request.Options.WaitSelector,
		},
	})
	var data []byte
	if outcome.Image != nil {
		data = outcome.Image.Data
	}
	r.record(start, request.HTML, request.Options, data, outcome.Image == nil)
	if outcome.Image == nil {
		return sdk.RenderOutcome{Text: outcome.Text, Err: outcome.Err}
	}
	image := sdk.RenderImage{Data: outcome.Image.Data, Width: outcome.Image.Width, Height: outcome.Image.Height}
	return sdk.RenderOutcome{Image: &image, Err: outcome.Err}
}

func (r *perfRenderer) record(start time.Time, html string, options sdk.RenderOptions, image []byte, fallback bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	r.renderMillis = append(r.renderMillis, float64(time.Since(start).Nanoseconds())/1e6)
	r.htmlBytes = append(r.htmlBytes, len(html))
	r.imageBytes = append(r.imageBytes, len(image))
	if fallback {
		r.fallbackCalls++
	}
	r.lastRenderHTML = html
	r.lastOptions = options
	if dir := os.Getenv("LOGIER_PERF_DUMP_DIR"); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("render-%03d-%d.html", r.calls, time.Now().UnixNano())), []byte(html), 0o644)
	}
}

func (r *perfRenderer) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = 0
	r.renderMillis = nil
	r.htmlBytes = nil
	r.imageBytes = nil
	r.fallbackCalls = 0
}

func (r *perfRenderer) snapshot() (calls int, renderMillis []float64, htmlBytes, imageBytes []int, fallbacks int, lastHTML string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls, append([]float64(nil), r.renderMillis...), append([]int(nil), r.htmlBytes...), append([]int(nil), r.imageBytes...), r.fallbackCalls, r.lastRenderHTML
}

// timedBackend mirrors the application store so the harness sees the exact
// per-call cost the handlers pay for state reads and writes.
type timedBackend struct {
	backend storage.Backend
	stats   *storeStats
}

func (b timedBackend) Scope(pluginID string) sdk.KVStore {
	return timedStore{next: b.backend.Scope(pluginID), stats: b.stats}
}
func (b timedBackend) Close() error { return b.backend.Close() }

type storeStats struct {
	mu    sync.Mutex
	getMS []float64
	setMS []float64
	delMS []float64
	bytes []int
}

func (s *storeStats) add(target *[]float64, start time.Time) {
	s.mu.Lock()
	*target = append(*target, float64(time.Since(start).Nanoseconds())/1e6)
	s.mu.Unlock()
}

func (s *storeStats) reset() {
	s.mu.Lock()
	s.getMS, s.setMS, s.delMS, s.bytes = nil, nil, nil, nil
	s.mu.Unlock()
}

func (s *storeStats) snapshot() (getMS, setMS []float64, totalValueBytes int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]float64(nil), s.getMS...), append([]float64(nil), s.setMS...), func() int {
		total := 0
		for _, value := range s.bytes {
			total += value
		}
		return total
	}()
}

type timedStore struct {
	next  sdk.KVStore
	stats *storeStats
}

func (s timedStore) Get(ctx context.Context, key string) ([]byte, error) {
	start := time.Now()
	value, err := s.next.Get(ctx, key)
	s.stats.add(&s.stats.getMS, start)
	return value, err
}

func (s timedStore) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	start := time.Now()
	err := s.next.Set(ctx, key, value, ttl)
	s.stats.mu.Lock()
	s.stats.bytes = append(s.stats.bytes, len(value))
	s.stats.mu.Unlock()
	s.stats.add(&s.stats.setMS, start)
	return err
}

func (s timedStore) Delete(ctx context.Context, key string) error {
	start := time.Now()
	err := s.next.Delete(ctx, key)
	s.stats.add(&s.stats.delMS, start)
	return err
}

func (s timedStore) SetNX(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	start := time.Now()
	stored, err := s.next.SetNX(ctx, key, value, ttl)
	s.stats.add(&s.stats.setMS, start)
	return stored, err
}

func (s timedStore) CompareAndSwap(ctx context.Context, key string, expectedOld, newValue []byte, ttl time.Duration) (bool, error) {
	start := time.Now()
	swapped, err := s.next.CompareAndSwap(ctx, key, expectedOld, newValue, ttl)
	s.stats.add(&s.stats.setMS, start)
	return swapped, err
}

type perfSender struct {
	mu       sync.Mutex
	count    int
	sendMS   []float64
	payloads []int
}

func (s *perfSender) SendMessage(_ context.Context, outgoing message.Outgoing) (message.Result, error) {
	start := time.Now()
	size := 0
	for _, segment := range outgoing.Message {
		if file, ok := segment.Data["file"].(string); ok {
			size += len(file)
		}
		if text, ok := segment.Data["text"].(string); ok {
			size += len(text)
		}
	}
	s.mu.Lock()
	s.count++
	s.sendMS = append(s.sendMS, float64(time.Since(start).Nanoseconds())/1e6)
	s.payloads = append(s.payloads, size)
	s.mu.Unlock()
	return message.Result{MessageID: 1}, nil
}

func (s *perfSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *perfSender) reset() {
	s.mu.Lock()
	s.count, s.sendMS, s.payloads = 0, nil, nil
	s.mu.Unlock()
}

func (s *perfSender) snapshot() (count int, sendMS []float64, payloads []int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.count, append([]float64(nil), s.sendMS...), append([]int(nil), s.payloads...)
}

type perfAvailability struct{}

func (perfAvailability) Active(string, int64, int64) bool { return true }

type perfScenario struct {
	Name        string
	Kind        string // "sign" | "fortune" | "help"
	Samples     int
	Concurrency int
	// Event builds one independent sample's event. sample indexes from 0.
	Event func(sample int) *event.Event
	// WarmRepeats runs the same event this many times BEFORE the timer starts,
	// so a repeat check-in is reached with the state a repeat expects while the
	// timed region still contains exactly one handler.
	WarmRepeats int
	// ExpectRenderCalls, when positive, asserts how many renders the single
	// timed handler made. Zero disables the check (help may serve a cached page).
	ExpectRenderCalls int
	// NoRender asserts that the timed handler sent without calling the renderer.
	// help_normal/help_paginated use it after a preparation render, so the row is
	// a cache hit and not a mix of first render and hits.
	NoRender bool
}

type perfSample struct {
	TotalMS       float64 `json:"total_ms"`
	StoreGetMS    float64 `json:"store_get_ms"`
	StoreSetMS    float64 `json:"store_set_ms"`
	RenderMS      float64 `json:"render_ms"`
	SendMS        float64 `json:"send_ms"`
	HTMLBytes     int     `json:"html_bytes"`
	ImageBytes    int     `json:"image_bytes"`
	PayloadBytes  int     `json:"payload_bytes"`
	RenderCalls   int     `json:"render_calls"`
	FallbackCalls int     `json:"fallback_calls"`
	ValueBytes    int     `json:"store_value_bytes"`
	// TimedHandlers is the number of handler invocations inside the timer. It is
	// always 1: preparation never contributes to total_ms.
	TimedHandlers int `json:"timed_handlers"`
}

type perfSummary struct {
	Name         string       `json:"name"`
	Kind         string       `json:"kind"`
	Samples      int          `json:"samples"`
	Concurrency  int          `json:"concurrency"`
	Rows         []perfSample `json:"rows"`
	TotalMS      perfStats    `json:"total_ms"`
	StoreGetMS   perfStats    `json:"store_get_ms"`
	StoreSetMS   perfStats    `json:"store_set_ms"`
	RenderMS     perfStats    `json:"render_ms"`
	SendMS       perfStats    `json:"send_ms"`
	HTMLBytes    perfStats    `json:"html_bytes"`
	ImageBytes   perfStats    `json:"image_bytes"`
	PayloadBytes perfStats    `json:"payload_bytes"`
	RenderCalls  int          `json:"render_calls"`
	Fallback     int          `json:"fallback_calls"`
}

type perfStats struct {
	N      int     `json:"n"`
	Median float64 `json:"median"`
	P95    float64 `json:"p95"`
	Max    float64 `json:"max"`
	Mean   float64 `json:"mean"`
}

type perfReport struct {
	GeneratedAt string         `json:"generated_at"`
	Head        string         `json:"head"`
	Samples     int            `json:"samples"`
	Concurrency int            `json:"concurrency"`
	GoVersion   string         `json:"go_version"`
	Scenarios   []perfSummary  `json:"scenarios"`
	SameHTML    *perfSummary   `json:"same_html_rerender,omitempty"`
	Go          map[string]any `json:"go_runtime"`
	Renderer    map[string]any `json:"renderer_metrics,omitempty"`
	Store       map[string]any `json:"store"`
	Notes       []string       `json:"notes"`
}

func TestLogierPerfBaseline(t *testing.T) {
	outPath := os.Getenv("LOGIER_PERF_OUT")
	if outPath == "" {
		t.Skip("set LOGIER_PERF_OUT (and LOGIER_PERF_RENDER_URL) to run the measured baseline")
	}
	renderURL := os.Getenv("LOGIER_PERF_RENDER_URL")
	if renderURL == "" {
		t.Fatal("LOGIER_PERF_RENDER_URL must point at a running go-render instance")
	}
	samples := envIntOr("LOGIER_PERF_SAMPLES", 10)
	concurrency := envIntOr("LOGIER_PERF_CONCURRENCY", 1)

	client, err := renderclient.NewClient(renderclient.Options{URL: renderURL, Timeout: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	renderer := &perfRenderer{client: client}
	// A real SQLite database in a fresh temporary directory, removed at the end
	// of the run: the harness must not leave fixture state behind.
	workDir, err := os.MkdirTemp("", "logier-perf-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(workDir)
	backendPath := filepath.Join(workDir, "logier-perf.db")
	backend, err := storage.Open(context.Background(), backendPath)
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	store := timedBackend{backend: backend, stats: &storeStats{}}
	sender := &perfSender{}

	scenarios := []perfScenario{
		{Name: "sign_first", Kind: "sign", Event: signEventForSample, ExpectRenderCalls: 1},
		// The first check-in for this sample is prepared outside the timer; the
		// measured command is exactly one repeat check-in.
		{Name: "sign_repeat", Kind: "sign", Event: signEventForSample, WarmRepeats: 1, ExpectRenderCalls: 1},
		{Name: "fortune_draw", Kind: "fortune", Event: fortuneEventForSample, ExpectRenderCalls: 1},
		// Help rows measure cache hits only: the preparation render is outside the
		// timer. First renders are measured separately by TestLogierPerfExtended.
		{Name: "help_normal", Kind: "help", Event: helpEventForSample, WarmRepeats: 1, NoRender: true},
		{Name: "help_paginated", Kind: "help_paginated", Event: helpEventForSample, WarmRepeats: 1, NoRender: true},
	}
	if filter := os.Getenv("LOGIER_PERF_SCENARIOS"); filter != "" {
		allowed := map[string]bool{}
		for _, name := range strings.Split(filter, ",") {
			allowed[strings.TrimSpace(name)] = true
		}
		kept := scenarios[:0]
		for _, scenario := range scenarios {
			if allowed[scenario.Name] {
				kept = append(kept, scenario)
			}
		}
		scenarios = kept
	}

	report := perfReport{
		GeneratedAt: time.Now().Format(time.RFC3339),
		Head:        os.Getenv("LOGIER_PERF_HEAD"),
		Samples:     samples,
		Concurrency: concurrency,
		GoVersion:   runtime.Version(),
		Notes: []string{
			"Real go-render process, real HTTP render client, real plugin dispatcher.",
			"Store: real SQLite file (logier-perf.db) in a temporary directory per run; not an in-memory KVStore.",
			"One sample times exactly one handler (timed_handlers=1); scenario preparation runs before the timer.",
			"help_normal/help_paginated are cache hits: a preparation render warms the per-plugin image cache and the timed handler must make zero renders. First renders are in perf_extended_test.go.",
			"Clock, nickname, catalogue and material are fixed by the fixture.",
			"Sample counts are small; P95 over few samples is an indicator, not a tail guarantee.",
		},
		Store: map[string]any{
			"kind": "sqlite",
			"file": "logier-perf.db (temporary directory, removed after the run)",
		},
	}

	var before runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)

	for _, scenario := range scenarios {
		scenario.Samples = samples
		scenario.Concurrency = concurrency
		summary := runPerfScenario(t, scenario, store, renderer, sender)
		report.Scenarios = append(report.Scenarios, summary)
		t.Logf("%s: n=%d median=%.2fms p95=%.2fms render_median=%.2fms html=%dB image=%dB",
			summary.Name, summary.TotalMS.N, summary.TotalMS.Median, summary.TotalMS.P95,
			summary.RenderMS.Median, int(summary.HTMLBytes.Median), int(summary.ImageBytes.Median))
	}

	// Re-render the exact card HTML captured above: measures the repeated
	// material cost without any state or business work.
	if html := lastHTML(renderer); html != "" {
		same := runSameHTMLScenario(t, html, lastOptions(renderer), samples, renderer, sender)
		report.SameHTML = &same
	}

	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	report.Go = map[string]any{
		"heap_alloc_delta_bytes": int64(after.HeapAlloc) - int64(before.HeapAlloc),
		"total_alloc_bytes":      after.TotalAlloc - before.TotalAlloc,
		"mallocs":                after.Mallocs - before.Mallocs,
		"num_gc":                 after.NumGC - before.NumGC,
	}
	if metricsURL := os.Getenv("LOGIER_PERF_METRICS_URL"); metricsURL != "" {
		values, err := scrapeRenderMetrics(metricsURL)
		if err != nil {
			t.Logf("renderer metrics unavailable: %v", err)
			report.Notes = append(report.Notes, "renderer /metrics scrape failed: "+err.Error())
		} else {
			report.Renderer = values
		}
	}

	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func runPerfScenario(t *testing.T, scenario perfScenario, store timedBackend, renderer *perfRenderer, sender *perfSender) perfSummary {
	t.Helper()
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{})
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	manager := pluginmanager.NewWithOptions(sender, logger, pluginmanager.Options{
		Stores: store, Config: registry, Render: renderer,
	})
	var plugin sdk.Plugin
	switch scenario.Kind {
	case "sign":
		plugin = logier.NewSign(logier.SignOptions{
			Now:      func() time.Time { return time.Date(2026, 11, 17, 10, 0, 0, 0, time.Local) },
			RandIntn: func(int) int { return 3 },
		})
	case "fortune":
		plugin = logier.NewFortune(logier.FortuneOptions{
			Now:  func() time.Time { return time.Date(2026, 11, 17, 10, 0, 0, 0, time.Local) },
			Rand: func(int) int { return 4 },
		})
	case "help":
		plugin = logier.NewHelp(logier.HelpOptions{Catalog: perfHelpCatalog(false), Active: perfAvailability{}})
	case "help_paginated":
		plugin = logier.NewHelp(logier.HelpOptions{Catalog: perfHelpCatalog(true), Active: perfAvailability{}})
	default:
		t.Fatalf("unknown scenario kind %q", scenario.Kind)
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := manager.Stop(ctx); err != nil {
			t.Errorf("Stop() error = %v", err)
		}
	}()

	summary := perfSummary{Name: scenario.Name, Kind: scenario.Kind, Samples: scenario.Samples, Concurrency: scenario.Concurrency}
	rows := make([]perfSample, 0, scenario.Samples)
	var rowsMu sync.Mutex
	// Stage attribution is only meaningful with one in-flight request: with
	// concurrency the shared renderer/store counters cannot be assigned to one
	// sample, so only the per-command wall time is recorded.
	attributeStages := scenario.Concurrency <= 1

	recordSample := func(event *event.Event) {
		if attributeStages {
			store.stats.reset()
			renderer.reset()
			sender.reset()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		start := time.Now()
		if err := manager.HandleEvent(ctx, event); err != nil {
			t.Errorf("%s: HandleEvent() error = %v", scenario.Name, err)
			return
		}
		row := perfSample{TotalMS: float64(time.Since(start).Microseconds()) / 1000, TimedHandlers: 1}
		if attributeStages {
			getMS, setMS, valueBytes := store.stats.snapshot()
			renderCalls, renderMillis, htmlBytes, imageBytes, fallbacks, _ := renderer.snapshot()
			sendCount, sendMS, payloads := sender.snapshot()
			row.StoreGetMS = sumFloat(getMS)
			row.StoreSetMS = sumFloat(setMS)
			row.RenderMS = sumFloat(renderMillis)
			row.SendMS = sumFloat(sendMS)
			row.RenderCalls = renderCalls
			row.FallbackCalls = fallbacks
			row.ValueBytes = valueBytes
			if len(htmlBytes) > 0 {
				row.HTMLBytes = htmlBytes[len(htmlBytes)-1]
			}
			if len(imageBytes) > 0 {
				row.ImageBytes = imageBytes[len(imageBytes)-1]
			}
			if len(payloads) > 0 {
				row.PayloadBytes = payloads[len(payloads)-1]
			}
			if renderCalls > 0 && sendCount == 0 {
				t.Errorf("%s: render produced %d images but nothing was sent", scenario.Name, renderCalls)
			}
			if scenario.ExpectRenderCalls > 0 && row.RenderCalls != scenario.ExpectRenderCalls {
				t.Errorf("%s: one timed handler made %d renders, want %d", scenario.Name, row.RenderCalls, scenario.ExpectRenderCalls)
			}
			if scenario.NoRender && row.RenderCalls != 0 {
				t.Errorf("%s: cache-hit handler made %d renders, want 0", scenario.Name, row.RenderCalls)
			}
		}
		rowsMu.Lock()
		rows = append(rows, row)
		rowsMu.Unlock()
	}

	// prepareSample reaches the state the measured command expects without
	// contributing to any sample's total_ms.
	prepareSample := func(event *event.Event) bool {
		if scenario.WarmRepeats <= 0 {
			return true
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		for i := 0; i < scenario.WarmRepeats; i++ {
			if err := manager.HandleEvent(ctx, event); err != nil {
				t.Errorf("%s: preparation HandleEvent() error = %v", scenario.Name, err)
				return false
			}
		}
		return true
	}

	run := func(sample int) {
		event := scenario.Event(sample)
		if !prepareSample(event) {
			return
		}
		recordSample(event)
	}

	if scenario.Concurrency <= 1 {
		for i := 0; i < scenario.Samples; i++ {
			run(i)
		}
	} else {
		batches := (scenario.Samples + scenario.Concurrency - 1) / scenario.Concurrency
		for b := 0; b < batches; b++ {
			var wg sync.WaitGroup
			for i := 0; i < scenario.Concurrency && b*scenario.Concurrency+i < scenario.Samples; i++ {
				wg.Add(1)
				go func(sample int) {
					defer wg.Done()
					run(sample)
				}(b*scenario.Concurrency + i)
			}
			wg.Wait()
		}
	}

	summary.Rows = rows
	summary.TotalMS = summarize(rows, func(row perfSample) float64 { return row.TotalMS })
	summary.StoreGetMS = summarize(rows, func(row perfSample) float64 { return row.StoreGetMS })
	summary.StoreSetMS = summarize(rows, func(row perfSample) float64 { return row.StoreSetMS })
	summary.RenderMS = summarize(rows, func(row perfSample) float64 { return row.RenderMS })
	summary.SendMS = summarize(rows, func(row perfSample) float64 { return row.SendMS })
	summary.HTMLBytes = summarize(rows, func(row perfSample) float64 { return float64(row.HTMLBytes) })
	summary.ImageBytes = summarize(rows, func(row perfSample) float64 { return float64(row.ImageBytes) })
	summary.PayloadBytes = summarize(rows, func(row perfSample) float64 { return float64(row.PayloadBytes) })
	for _, row := range rows {
		summary.RenderCalls += row.RenderCalls
		summary.Fallback += row.FallbackCalls
	}
	return summary
}

func runSameHTMLScenario(t *testing.T, html string, options sdk.RenderOptions, samples int, renderer *perfRenderer, sender *perfSender) perfSummary {
	t.Helper()
	summary := perfSummary{Name: "same_html_rerender", Kind: "render_only", Samples: samples, Concurrency: 1}
	rows := make([]perfSample, 0, samples)
	for i := 0; i < samples; i++ {
		renderer.reset()
		start := time.Now()
		if _, err := renderer.Render(context.Background(), sdk.RenderRequest{HTML: html, Options: options}); err != nil {
			t.Fatalf("same html render failed: %v", err)
		}
		row := perfSample{TotalMS: float64(time.Since(start).Microseconds()) / 1000}
		calls, renderMillis, htmlBytes, imageBytes, _, _ := renderer.snapshot()
		row.RenderCalls = calls
		row.RenderMS = sumFloat(renderMillis)
		if len(htmlBytes) > 0 {
			row.HTMLBytes = htmlBytes[0]
		}
		if len(imageBytes) > 0 {
			row.ImageBytes = imageBytes[0]
		}
		rows = append(rows, row)
	}
	summary.Rows = rows
	summary.TotalMS = summarize(rows, func(row perfSample) float64 { return row.TotalMS })
	summary.RenderMS = summarize(rows, func(row perfSample) float64 { return row.RenderMS })
	summary.HTMLBytes = summarize(rows, func(row perfSample) float64 { return float64(row.HTMLBytes) })
	summary.ImageBytes = summarize(rows, func(row perfSample) float64 { return float64(row.ImageBytes) })
	summary.RenderCalls = len(rows)
	_ = sender
	return summary
}

func lastHTML(renderer *perfRenderer) string {
	renderer.mu.Lock()
	defer renderer.mu.Unlock()
	return renderer.lastRenderHTML
}

func lastOptions(renderer *perfRenderer) sdk.RenderOptions {
	renderer.mu.Lock()
	defer renderer.mu.Unlock()
	return renderer.lastOptions
}

func signEventForSample(sample int) *event.Event {
	return &event.Event{
		PostType: "message", MessageType: "group", SelfID: 10,
		UserID: int64(1000 + sample), GroupID: 100, MessageID: int64(7000 + sample),
		Message: []message.Segment{message.Text("#签到")},
		Sender:  event.Sender{UserID: int64(1000 + sample), Nickname: "固定昵称"},
	}
}

func fortuneEventForSample(sample int) *event.Event {
	return &event.Event{
		PostType: "message", MessageType: "group", SelfID: 10,
		UserID: int64(2000 + sample), GroupID: 100, MessageID: int64(8000 + sample),
		Message: []message.Segment{message.Text("#运势")},
		Sender:  event.Sender{UserID: int64(2000 + sample), Nickname: "固定昵称"},
	}
}

func helpEventForSample(int) *event.Event {
	return &event.Event{
		PostType: "message", MessageType: "group", SelfID: 10,
		UserID: 3000, GroupID: 100, MessageID: 9000,
		Message: []message.Segment{message.Text("#鸢尾花帮助")},
		Sender:  event.Sender{UserID: 3000, Nickname: "固定昵称"},
	}
}

// perfHelpCatalog reproduces the shipped menu shape for the normal case and a
// bounded stress catalogue that forces a real second page.
func perfHelpCatalog(paginated bool) []logier.HelpGroup {
	if paginated {
		groups := make([]logier.HelpGroup, 0, 6)
		for g := 0; g < 6; g++ {
			items := make([]logier.HelpItem, 0, 4)
			for i := 0; i < 4; i++ {
				items = append(items, logier.HelpItem{
					Title:    fmt.Sprintf("分组%d的命令%d（较长标题用于两行钳制）", g+1, i+1),
					Desc:     "这是一段用于验证分页边界的说明文字，长度足以占满两行并撑高卡片。",
					PluginID: logier.SignPluginID,
					Icon:     g*4 + i + 1,
				})
			}
			groups = append(groups, logier.HelpGroup{Name: fmt.Sprintf("分组%d", g+1), Items: items})
		}
		return groups
	}
	return []logier.HelpGroup{
		{Name: "今日系列", Items: []logier.HelpItem{
			{Title: "#今日运势 / #运势", Desc: "抽取今日运势；悔签每天限一次", PluginID: logier.FortunePluginID, Icon: 8},
			{Title: "#签到 / #打卡", Desc: "每日签到，累计好感与群内排名", PluginID: logier.SignPluginID, Icon: 7},
			{Title: "marry / 今日老婆", Desc: "在群里抽取今日老婆（仅群聊）", PluginID: logier.MarryPluginID, Icon: 11},
			{Title: "#算一卦 / #算卦", Desc: "带着问题算一卦；悔卦每天限一次", PluginID: logier.SuanGuaPluginID, Icon: 9},
		}},
		{Name: "表情包", Items: []logier.HelpItem{
			{Title: "#表情包 / 分类别名", Desc: "随机发送内置分类；默认构建无真实素材", PluginID: logier.EmojiHubPluginID, Icon: 1},
			{Title: "戳一戳", Desc: "戳机器人时回复离线占位表情", PluginID: logier.PluginID, Icon: 2},
			{Title: "#图片指令", Desc: "列出可用图片指令；素材仅来自本地图库", PluginID: logier.CustomAPIPluginID, Icon: 83},
		}},
		{Name: "鹿", Items: []logier.HelpItem{
			{Title: "鹿 / 补鹿N / 戒鹿N / 看鹿", Desc: "记录每日鹿次数，补录、戒除并查看个人月历", PluginID: "deer.core", Icon: 24},
			{Title: "鹿榜 / 戒鹿榜", Desc: "查看当前群的本月鹿榜", PluginID: "deer.core", Icon: 68},
			{Title: "添加鹿友 / 绝交鹿友 / 我的鹿友", Desc: "管理鹿友授权与名单：B 可帮 A", PluginID: "deer.core", Icon: 78},
		}},
		{Name: "塔罗", Items: []logier.HelpItem{
			{Title: "#塔罗牌 / #塔罗", Desc: "离线抽一张牌，正逆位与完整静态释义", PluginID: logier.TarotPluginID, Icon: 13},
			{Title: "#占卜", Desc: "无放回抽三张不同牌，分页展示完整释义", PluginID: logier.TarotPluginID, Icon: 14},
			{Title: "#彩虹塔罗牌", Desc: "从 0–21 大阿尔卡那抽一张原创彩色卡", PluginID: logier.TarotPluginID, Icon: 15},
		}},
	}
}

func summarize(rows []perfSample, pick func(perfSample) float64) perfStats {
	values := make([]float64, 0, len(rows))
	for _, row := range rows {
		values = append(values, pick(row))
	}
	return statsOf(values)
}

func statsOf(values []float64) perfStats {
	stats := perfStats{N: len(values)}
	if len(values) == 0 {
		return stats
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	stats.Median = medianOf(sorted)
	stats.Max = sorted[len(sorted)-1]
	sum := 0.0
	for _, value := range sorted {
		sum += value
	}
	stats.Mean = sum / float64(len(sorted))
	index := int(math.Ceil(0.95*float64(len(sorted)))) - 1
	if index < 0 {
		index = 0
	}
	if index >= len(sorted) {
		index = len(sorted) - 1
	}
	stats.P95 = sorted[index]
	return stats
}

func medianOf(sorted []float64) float64 {
	n := len(sorted)
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}

func sumFloat(values []float64) float64 {
	sum := 0.0
	for _, value := range values {
		sum += value
	}
	return sum
}

func envIntOr(name string, fallback int) int {
	raw := os.Getenv(name)
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}

// scrapeRenderMetrics reads the two renderer histograms that separate queue
// wait from render work. Only the aggregate count/sum and the P95 bucket are
// reported; the scrape is best-effort and never fails the measurement.
func scrapeRenderMetrics(url string) (map[string]any, error) {
	client := &http.Client{Timeout: 3 * time.Second}
	response, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	result := map[string]any{}
	for _, family := range []string{"render_duration_seconds", "render_queue_wait_seconds"} {
		count, sum, p95, err := parseHistogram(string(body), family)
		if err != nil {
			return nil, err
		}
		result[family] = map[string]any{"count": count, "sum_seconds": sum, "mean_seconds": safeMean(sum, count), "p95_seconds": p95}
	}
	result["browser_starts_total"] = parseGaugeSum(string(body), "render_browser_starts_total")
	return result, nil
}

func parseHistogram(body, family string) (count int, sum, p95 float64, err error) {
	lines := strings.Split(body, "\n")
	buckets := map[float64]int{}
	seen := false
	for _, line := range lines {
		if strings.HasPrefix(line, "#") || !strings.HasPrefix(line, family) {
			continue
		}
		seen = true
		nameAndLabels, valueText, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		value, parseErr := strconv.ParseFloat(strings.TrimSpace(valueText), 64)
		if parseErr != nil {
			continue
		}
		switch {
		case strings.HasPrefix(nameAndLabels, family+"_bucket"):
			le := labelValue(nameAndLabels, "le")
			if le == "+Inf" {
				count = int(value)
				continue
			}
			bound, parseErr := strconv.ParseFloat(le, 64)
			if parseErr == nil {
				buckets[bound] = int(value)
			}
		case strings.HasPrefix(nameAndLabels, family+"_sum"):
			sum = value
		case strings.HasPrefix(nameAndLabels, family+"_count"):
			if count == 0 {
				count = int(value)
			}
		}
	}
	if !seen {
		return 0, 0, 0, fmt.Errorf("metric family %q not found", family)
	}
	if count > 0 {
		index := int(math.Ceil(0.95*float64(count))) - 1
		if index < 0 {
			index = 0
		}
		sorted := make([]float64, 0, len(buckets))
		for bound := range buckets {
			sorted = append(sorted, bound)
		}
		sort.Float64s(sorted)
		for _, bound := range sorted {
			if buckets[bound] >= index+1 {
				p95 = bound
				break
			}
		}
	}
	return count, sum, p95, nil
}

func parseGaugeSum(body, name string) float64 {
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, name+" ") {
			fields := strings.Fields(line)
			if len(fields) == 2 {
				value, err := strconv.ParseFloat(fields[1], 64)
				if err == nil {
					return value
				}
			}
		}
	}
	return 0
}

func labelValue(line, label string) string {
	start := strings.Index(line, label+"=\"")
	if start < 0 {
		return ""
	}
	start += len(label) + 2
	end := strings.Index(line[start:], "\"")
	if end < 0 {
		return ""
	}
	return line[start : start+end]
}

func safeMean(sum float64, count int) float64 {
	if count == 0 {
		return 0
	}
	return sum / float64(count)
}
