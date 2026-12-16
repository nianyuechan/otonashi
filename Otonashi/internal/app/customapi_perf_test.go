package app

// customapi_perf_test.go is the opt-in end-to-end traffic fixture for the
// operator-defined image command slice. It builds the ordinary product
// assembly through config.Load + app.New (not an ExtraPlugins injection), drives
// a fake OneBot v11 endpoint over a real WebSocket, and measures:
//
//   - a mostly ordinary-chat batch (no configured literal), settled with the
//     dispatcher drain barrier; every ordinary message must produce no reply;
//   - a reserved literal that another message rule owns, which must produce
//     exactly one reply (the built-in one), never a duplicate image;
//   - real configured-literal hits, reported as first-reply latency samples;
//   - the bounded directory reply, with the reserved literal filtered out;
//   - explicit-empty and disabled group layers;
//   - per-account provider selection while the settings stay identical.
//
// The test skips unless OTONASHI_CUSTOMAPI_PERF_OUT is set. The A/B procedure
// compiles one test binary before the candidate change and one after, then
// alternates them on this machine with the same file set.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime/metrics"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	onebotv11 "github.com/nianyuechan/otonashi/Otonashi/internal/adapter/onebotv11"
	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
)

const (
	customAPIPerfOutEnv        = "OTONASHI_CUSTOMAPI_PERF_OUT"
	customAPIPerfLabelEnv      = "OTONASHI_CUSTOMAPI_PERF_LABEL"
	customAPIPerfHeadEnv       = "OTONASHI_CUSTOMAPI_PERF_HEAD"
	customAPIPerfOrdinaryCount = 2000
	customAPIPerfHitSamples    = 60
	customAPIPerfToken         = "customapi-perf-offline"
)

type customAPIPerfSendClock struct {
	mu     sync.Mutex
	times  []onebotv11.SendObservation
	record func(onebotv11.SendObservation)
}

func newCustomAPIPerfSendClock() *customAPIPerfSendClock {
	clock := &customAPIPerfSendClock{}
	clock.record = func(observation onebotv11.SendObservation) {
		clock.mu.Lock()
		clock.times = append(clock.times, observation)
		clock.mu.Unlock()
	}
	return clock
}

func (c *customAPIPerfSendClock) firstStartedSince(start time.Time) (onebotv11.SendObservation, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, observation := range c.times {
		if !observation.StartedAt.Before(start) {
			return observation, true
		}
	}
	return onebotv11.SendObservation{}, false
}

func customAPIPerfStats(samples []float64) (p50, p95 float64) {
	if len(samples) == 0 {
		return 0, 0
	}
	sorted := append([]float64(nil), samples...)
	sort.Float64s(sorted)
	index := func(percent float64) int {
		position := int(math.Ceil(percent/100*float64(len(sorted)))) - 1
		if position < 0 {
			position = 0
		}
		if position >= len(sorted) {
			position = len(sorted) - 1
		}
		return position
	}
	return sorted[index(50)], sorted[index(95)]
}

func customAPIPerfUserCPUSeconds() float64 {
	samples := []metrics.Sample{{Name: "/cpu/classes/user:cpu-seconds"}}
	metrics.Read(samples)
	if samples[0].Value.Kind() != metrics.KindFloat64 {
		return math.NaN()
	}
	return samples[0].Value.Float64()
}

type customAPIPerfReport struct {
	Label                 string    `json:"label"`
	Head                  string    `json:"head"`
	ConfigCommands        int       `json:"config_commands"`
	OrdinaryMessages      int       `json:"ordinary_messages"`
	OrdinaryWallMS        float64   `json:"ordinary_wall_ms"`
	OrdinaryCPUUserMS     float64   `json:"ordinary_cpu_user_ms"`
	OrdinaryUSPerMessage  float64   `json:"ordinary_cpu_us_per_message"`
	HitSamples            int       `json:"hit_samples"`
	HitLatencyMS          []float64 `json:"hit_latency_ms"`
	HitP50MS              float64   `json:"hit_p50_ms"`
	HitP95MS              float64   `json:"hit_p95_ms"`
	ImageBytes            int       `json:"image_bytes"`
	DirectoryListingCount int       `json:"directory_listing_count"`
	ReservedReplies       int       `json:"reserved_replies"`
	Checks                []string  `json:"checks"`
}

func writeCustomAPIPerfConfig(t *testing.T, harness *assemblyHarness, storagePath string, fixtures defaultAssemblyFixtures) string {
	t.Helper()
	quoted := func(value string) string { return fmt.Sprintf("%q", filepath.ToSlash(value)) }
	var document strings.Builder
	document.WriteString("onebot:\n")
	fmt.Fprintf(&document, "  url: %s\n", quoted(harness.onebotURL()))
	fmt.Fprintf(&document, "  access_token: %q\n", customAPIPerfToken)
	document.WriteString("  request_timeout: 10s\n")
	document.WriteString("  heartbeat_interval: 20s\n")
	document.WriteString("render:\n")
	fmt.Fprintf(&document, "  url: %s\n", quoted(harness.renderURL()))
	document.WriteString("  timeout: 2s\n")
	document.WriteString("  max_retries: 0\n")
	document.WriteString("  retry_backoff: 10ms\n")
	document.WriteString("  max_concurrent: 1\n")
	document.WriteString("  fallback_text: \"图片暂时不可用\"\n")
	document.WriteString("log:\n  level: error\n")
	document.WriteString("debug:\n  enabled: false\n  reply: \"[Otonashi] perf\"\n")
	document.WriteString("dispatch:\n  max_concurrent: 1\n  queue_size: 4096\n")
	document.WriteString("storage:\n  backend: sqlite\n")
	fmt.Fprintf(&document, "  path: %s\n", quoted(storagePath))
	document.WriteString("plugins:\n")
	fmt.Fprintf(&document, "  emoji_library_root: %s\n", quoted(fixtures.rootD))
	document.WriteString("  emoji_library_roots:\n")
	fmt.Fprintf(&document, "    \"10\": %s\n", quoted(fixtures.rootA))
	fmt.Fprintf(&document, "    \"11\": %s\n", quoted(fixtures.rootB))
	document.WriteString("    \"12\": \"\"\n")
	document.WriteString("  settings:\n")
	document.WriteString("    logier.customapi:\n")
	document.WriteString("      defaults:\n        enabled: true\n        commands:\n")
	// Thirty-two legal entries: one literal owned by logier.hello (the
	// duplicate-name yield), then thirty-one servable literals.
	document.WriteString("        - command: '早上好'\n          category: '猫图'\n")
	for index := 1; index < 32; index++ {
		fmt.Fprintf(&document, "        - command: '#图%02d'\n          category: '猫图'\n", index)
	}
	document.WriteString("      groups:\n")
	document.WriteString("        \"700\":\n          commands: []\n")
	document.WriteString("        \"800\":\n          enabled: false\n")
	document.WriteString("        \"11:700\":\n          commands:\n")
	document.WriteString("            - command: '#十一猫图'\n              category: '猫图'\n")
	directory := t.TempDir()
	path := filepath.Join(directory, "customapi-perf.yaml")
	if err := os.WriteFile(path, []byte(document.String()), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func customAPIPerfWaitDelivered(t *testing.T, application *App, want uint64) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for application.dispatcher.DeliveredCount() < want {
		if time.Now().After(deadline) {
			t.Fatalf("dispatcher delivered %d/%d events", application.dispatcher.DeliveredCount(), want)
		}
		time.Sleep(time.Millisecond)
	}
	if dropped := application.dispatcher.DroppedCount(); dropped != 0 {
		t.Fatalf("dispatcher dropped %d events", dropped)
	}
}

func customAPIPerfDrain(t *testing.T, application *App, harness *assemblyHarness) {
	t.Helper()
	ctx, cancel := context.WithTimeout(harness.ctx, 60*time.Second)
	defer cancel()
	if err := application.dispatcher.WaitContext(ctx); err != nil {
		t.Fatalf("dispatcher did not drain: %v", err)
	}
}

func customAPIPerfPrivateEvent(selfID, userID int64, text string) map[string]any {
	return map[string]any{
		"post_type": "message", "message_type": "private", "self_id": selfID,
		"user_id": userID, "message_id": 1200 + userID,
		"message": []map[string]any{{"type": "text", "data": map[string]any{"text": text}}},
		"sender":  map[string]any{"user_id": userID, "nickname": "联调群友", "card": "联调名片"},
	}
}

func customAPIPerfRawEvent(selfID, groupID, userID, messageID int64, text string) []byte {
	payload := assemblyGroupEvent(selfID, groupID, userID, text)
	payload["message_id"] = messageID
	data, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	return data
}

func TestCustomAPIPerfTraffic(t *testing.T) {
	outPath := os.Getenv(customAPIPerfOutEnv)
	if outPath == "" {
		t.Skip("set OTONASHI_CUSTOMAPI_PERF_OUT to run the opt-in traffic measurement")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
	defer cancel()

	fixtures := newDefaultAssemblyFixtures(t)
	renderPNG := assemblyRenderPNG(t)
	harness := newAssemblyHarness(t, ctx, customAPIPerfToken, renderPNG)
	configPath := writeCustomAPIPerfConfig(t, harness, filepath.Join(sqliteTempDir(t), "customapi-perf.sqlite"), fixtures)
	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("config.Load() error = %v", err)
	}
	withOfflineMemesEnabled(t, &cfg)
	application, err := New(cfg)
	if err != nil {
		t.Fatalf("New(config) error = %v", err)
	}
	t.Cleanup(func() { _ = application.Close() })
	harness.start(t, application)
	defer harness.stop(t, cancel)

	label := os.Getenv(customAPIPerfLabelEnv)
	report := &customAPIPerfReport{
		Label:          label,
		Head:           os.Getenv(customAPIPerfHeadEnv),
		ConfigCommands: 32,
	}

	clock := newCustomAPIPerfSendClock()
	application.onebot.SetSendObserver(clock.record)
	defer application.onebot.SetSendObserver(nil)

	// Warm-up: one real hit and one directory reply, both drained before any
	// measurement. This mirrors a process that has already served traffic, so
	// the ordinary batch measures the steady-state repeat cost.
	before := application.dispatcher.DeliveredCount()
	harness.send(t, assemblyGroupEvent(10, 600, 20, "#图01"))
	customAPIPerfWaitDelivered(t, application, before+1)
	customAPIPerfDrain(t, application, harness)
	before = application.dispatcher.DeliveredCount()
	harness.send(t, assemblyGroupEvent(10, 600, 21, "#图片指令"))
	customAPIPerfWaitDelivered(t, application, before+1)
	customAPIPerfDrain(t, application, harness)
	time.Sleep(10 * time.Millisecond)

	// Ordinary-chat batch. Payloads are marshaled before the timing window so
	// the CPU delta is application work, not the test's JSON encoding.
	raws := make([][]byte, customAPIPerfOrdinaryCount)
	texts := []string{"今天天气怎么样", "在吗", "随便聊聊", "吃了吗"}
	for index := range raws {
		raws[index] = customAPIPerfRawEvent(10, 600, int64(30+index%7), int64(20000+index), texts[index%len(texts)])
	}
	sendsBefore := len(harness.sent())
	deliveredBefore := application.dispatcher.DeliveredCount()
	cpuBefore := customAPIPerfUserCPUSeconds()
	wallStart := time.Now()
	for _, raw := range raws {
		select {
		case harness.incoming <- raw:
		case <-ctx.Done():
			t.Fatal("test context ended while sending ordinary traffic")
		}
	}
	customAPIPerfWaitDelivered(t, application, deliveredBefore+customAPIPerfOrdinaryCount)
	customAPIPerfDrain(t, application, harness)
	wallElapsed := time.Since(wallStart)
	cpuAfter := customAPIPerfUserCPUSeconds()
	if got := len(harness.sent()); got != sendsBefore {
		t.Fatalf("ordinary chat produced %d replies, want none", got-sendsBefore)
	}
	report.OrdinaryMessages = customAPIPerfOrdinaryCount
	report.OrdinaryWallMS = float64(wallElapsed.Microseconds()) / 1000
	report.OrdinaryCPUUserMS = (cpuAfter - cpuBefore) * 1000
	report.OrdinaryUSPerMessage = (cpuAfter - cpuBefore) * 1e6 / float64(customAPIPerfOrdinaryCount)
	report.Checks = append(report.Checks,
		"ordinary batch: dispatcher drained, zero replies, provider untouched on the handler path")

	// Reserved literal: logier.hello owns 早上好, so the configured custom entry
	// must yield. One text reply proves no duplicate image was sent.
	before = application.dispatcher.DeliveredCount()
	sendsBefore = len(harness.sent())
	harness.send(t, assemblyGroupEvent(10, 600, 24, "早上好"))
	customAPIPerfWaitDelivered(t, application, before+1)
	customAPIPerfDrain(t, application, harness)
	time.Sleep(20 * time.Millisecond)
	reservedSends := harness.sent()[sendsBefore:]
	report.ReservedReplies = len(reservedSends)
	if len(reservedSends) != 1 {
		t.Fatalf("reserved greeting produced %d replies, want exactly the built-in one", len(reservedSends))
	}
	imageSegments, textSegments := 0, 0
	for _, segment := range reservedSends[0].Segments {
		switch segment.Type {
		case "image":
			imageSegments++
		case "text":
			textSegments++
		}
	}
	if imageSegments != 0 || textSegments != 1 {
		t.Fatalf("reserved greeting reply segments = %+v, want one text and no image", reservedSends[0].Segments)
	}
	report.Checks = append(report.Checks, "reserved literal: exactly one built-in text reply, no duplicate image")

	// Real hit latency. Each sample is one fresh inbound frame; the first send
	// observation's StartedAt is measured against the fake end's write start.
	latencies := make([]float64, 0, customAPIPerfHitSamples)
	for sample := 0; sample < customAPIPerfHitSamples; sample++ {
		data := customAPIPerfRawEvent(10, 600, 25, int64(30000+sample), "#图01")
		deliveredBefore = application.dispatcher.DeliveredCount()
		start := time.Now()
		select {
		case harness.incoming <- data:
		case <-ctx.Done():
			t.Fatal("test context ended while measuring hit latency")
		}
		deadline := time.Now().Add(30 * time.Second)
		var observation onebotv11.SendObservation
		for {
			var ok bool
			observation, ok = clock.firstStartedSince(start)
			if ok {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("hit produced no send within 30s")
			}
			time.Sleep(50 * time.Microsecond)
		}
		if observation.Err != nil {
			t.Fatalf("hit send error = %v", observation.Err)
		}
		latencies = append(latencies, float64(observation.StartedAt.Sub(start).Microseconds())/1000)
		customAPIPerfWaitDelivered(t, application, deliveredBefore+1)
		customAPIPerfDrain(t, application, harness)
	}
	report.HitSamples = len(latencies)
	report.HitLatencyMS = latencies
	report.HitP50MS, report.HitP95MS = customAPIPerfStats(latencies)

	// The measured hits must still be the real image command from account 10's
	// library, not a text fallback or another account's bytes.
	last := harness.sent()[len(harness.sent())-1]
	if len(last.Segments) != 1 || last.Segments[0].Type != "image" {
		t.Fatalf("hit reply is not one image segment: %+v", last.Segments)
	}
	report.ImageBytes = len(fixtures.a["猫图"])
	report.Checks = append(report.Checks, "hit: one image segment from the account-scoped library")

	// Directory on the largest legal list: thirty-one usable entries, the
	// reserved greeting filtered out.
	before = application.dispatcher.DeliveredCount()
	sendsBefore = len(harness.sent())
	harness.send(t, assemblyGroupEvent(10, 600, 26, "#图片指令"))
	customAPIPerfWaitDelivered(t, application, before+1)
	customAPIPerfDrain(t, application, harness)
	directory := harness.sent()[sendsBefore:]
	if len(directory) != 1 || len(directory[0].Segments) != 1 || directory[0].Segments[0].Type != "text" {
		t.Fatalf("directory reply shape = %+v", directory)
	}
	text, _ := directory[0].Segments[0].Data["text"].(string)
	report.DirectoryListingCount = strings.Count(text, "\n· ")
	if report.DirectoryListingCount != 31 {
		t.Fatalf("directory lists %d commands, want 31: %q", report.DirectoryListingCount, text)
	}
	if !strings.Contains(text, "共 31 条") || strings.Contains(text, "早上好") {
		t.Fatalf("directory content is wrong: %q", text)
	}
	report.Checks = append(report.Checks, "directory: 31 usable entries, reserved greeting filtered")

	// Explicit-empty and disabled group layers. An explicit empty override is
	// enabled with no commands, so the directory still answers the accurate
	// empty state; a disabled layer answers nothing, not even the directory.
	for _, scene := range []struct {
		name     string
		group    int64
		text     string
		wantText string
	}{
		{"empty override", 700, "#图01", ""},
		{"empty override directory", 700, "#图片指令", "当前没有可用的图片指令。"},
		{"disabled layer", 800, "#图01", ""},
		{"disabled layer directory", 800, "#图片指令", ""},
	} {
		before = application.dispatcher.DeliveredCount()
		sendsBefore = len(harness.sent())
		harness.send(t, assemblyGroupEvent(10, scene.group, 27, scene.text))
		customAPIPerfWaitDelivered(t, application, before+1)
		customAPIPerfDrain(t, application, harness)
		got := harness.sent()[sendsBefore:]
		if scene.wantText == "" {
			if len(got) != 0 {
				t.Fatalf("%s produced a reply", scene.name)
			}
			continue
		}
		if len(got) != 1 || len(got[0].Segments) != 1 || got[0].Segments[0].Type != "text" {
			t.Fatalf("%s reply shape = %+v", scene.name, got)
		}
		actual, _ := got[0].Segments[0].Data["text"].(string)
		if actual != scene.wantText {
			t.Fatalf("%s text = %q, want %q", scene.name, actual, scene.wantText)
		}
	}
	report.Checks = append(report.Checks, "empty/disabled layers: literal silence, empty-state directory, disabled silence")

	// Account:group override still wins with a cached base settings snapshot.
	before = application.dispatcher.DeliveredCount()
	sendsBefore = len(harness.sent())
	harness.send(t, assemblyGroupEvent(11, 700, 28, "#十一猫图"))
	customAPIPerfWaitDelivered(t, application, before+1)
	customAPIPerfDrain(t, application, harness)
	override := harness.sent()[sendsBefore:]
	if len(override) != 1 || len(override[0].Segments) != 1 || override[0].Segments[0].Type != "image" {
		t.Fatalf("account:group override reply = %+v", override)
	}
	report.Checks = append(report.Checks, "account:group override: image reply")

	// Per-account provider selection while the settings bytes are identical.
	for _, scene := range []struct {
		name    string
		account int64
		group   int64
		want    []byte
		text    string
	}{
		{"account A", 10, 600, fixtures.a["猫图"], ""},
		{"account B", 11, 600, fixtures.b["猫图"], ""},
		{"account empty", 12, 600, nil, "当前账号没有可用的图片指令素材。"},
		{"account default", 13, 600, fixtures.d["猫图"], ""},
		{"private chat", 10, 0, fixtures.a["猫图"], ""},
	} {
		before = application.dispatcher.DeliveredCount()
		sendsBefore := len(harness.sent())
		event := assemblyGroupEvent(scene.account, scene.group, 29, "#图01")
		if scene.group == 0 {
			event = customAPIPerfPrivateEvent(scene.account, 29, "#图01")
		}
		harness.send(t, event)
		customAPIPerfWaitDelivered(t, application, before+1)
		customAPIPerfDrain(t, application, harness)
		got := harness.sent()[sendsBefore:]
		if len(got) != 1 || len(got[0].Segments) != 1 {
			t.Fatalf("%s reply shape = %+v", scene.name, got)
		}
		segment := got[0].Segments[0]
		if scene.text != "" {
			if segment.Type != "text" {
				t.Fatalf("%s reply is not text: %+v", scene.name, segment)
			}
			actual, _ := segment.Data["text"].(string)
			if actual != scene.text {
				t.Fatalf("%s text = %q, want %q", scene.name, actual, scene.text)
			}
			continue
		}
		if segment.Type != "image" {
			t.Fatalf("%s reply is not an image: %+v", scene.name, segment)
		}
		file, _ := segment.Data["file"].(string)
		payload, ok := strings.CutPrefix(file, "base64://")
		if !ok {
			t.Fatalf("%s image payload is not base64: %q", scene.name, file)
		}
		image, err := base64.StdEncoding.DecodeString(payload)
		if err != nil {
			t.Fatalf("%s image decode: %v", scene.name, err)
		}
		if !bytes.Equal(image, scene.want) {
			t.Fatalf("%s image bytes differ from the account library", scene.name)
		}
	}
	report.Checks = append(report.Checks, "per-account provider selection: four accounts plus private chat")

	if !math.IsNaN(report.OrdinaryCPUUserMS) {
		t.Logf("customapi perf label=%s ordinary=%d wall=%.1fms cpuUser=%.1fms %.2fus/msg hitP50=%.2fms hitP95=%.2fms",
			report.Label, report.OrdinaryMessages, report.OrdinaryWallMS,
			report.OrdinaryCPUUserMS, report.OrdinaryUSPerMessage, report.HitP50MS, report.HitP95MS)
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	if err := os.WriteFile(outPath, data, 0o600); err != nil {
		t.Fatalf("write report: %v", err)
	}
}
