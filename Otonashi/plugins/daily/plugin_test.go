package daily

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestDescriptorConfigSchemaAndRegister(t *testing.T) {
	instance := New()
	descriptor := instance.Descriptor()
	if descriptor.ID != PluginID || descriptor.Version != Version || len(descriptor.Events) != 1 || descriptor.Events[0] != "message" {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	if len(descriptor.Capabilities) != 2 {
		t.Fatalf("descriptor capabilities = %v, want messages/storage only", descriptor.Capabilities)
	}
	capabilities := map[sdk.Capability]bool{}
	for _, capability := range descriptor.Capabilities {
		capabilities[capability] = true
	}
	for _, want := range []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityStorage} {
		if !capabilities[want] {
			t.Fatalf("descriptor capabilities = %v, missing %q", descriptor.Capabilities, want)
		}
	}
	provider, ok := instance.(sdk.ConfigSchemaProvider)
	if !ok {
		t.Fatal("daily does not implement ConfigSchemaProvider")
	}
	schema := provider.ConfigSchema()
	if err := schema.Validate(); err != nil {
		t.Fatalf("ConfigSchema invalid: %v", err)
	}
	wantKinds := map[string]sdk.ConfigFieldKind{
		"enabled":              sdk.ConfigFieldBool,
		"moyu_enabled":         sdk.ConfigFieldBool,
		"news_enabled":         sdk.ConfigFieldBool,
		"bangumi_push_enabled": sdk.ConfigFieldBool,
		"push_time":            sdk.ConfigFieldString,
		"push_groups":          sdk.ConfigFieldList,
		"cache_minutes":        sdk.ConfigFieldInt,
		"max_image_mb":         sdk.ConfigFieldInt,
	}
	if len(schema.Fields) != len(wantKinds) {
		t.Fatalf("schema fields = %d, want %d", len(schema.Fields), len(wantKinds))
	}
	fields := map[string]sdk.ConfigField{}
	for _, field := range schema.Fields {
		fields[field.Key] = field
		if wantKinds[field.Key] != field.Kind || field.Title == "" || field.Description == "" {
			t.Fatalf("field = %+v, want kind %s with title/description", field, wantKinds[field.Key])
		}
	}
	if fields["enabled"].Default != true || fields["moyu_enabled"].Default != true ||
		fields["news_enabled"].Default != true || fields["bangumi_push_enabled"].Default != true {
		t.Fatalf("bool defaults = %+v", fields)
	}
	if fields["push_time"].Default != "09:00" {
		t.Fatalf("push_time default = %#v", fields["push_time"].Default)
	}
	if list, ok := fields["push_groups"].Default.([]string); !ok || len(list) != 0 {
		t.Fatalf("push_groups default = %#v", fields["push_groups"].Default)
	}
	if fields["cache_minutes"].Default != 30 {
		t.Fatalf("cache_minutes default = %#v", fields["cache_minutes"].Default)
	}
	maxImage := fields["max_image_mb"]
	if maxImage.Default != 5 || maxImage.Max == nil || *maxImage.Max != 10 {
		t.Fatalf("max_image_mb field = %+v", maxImage)
	}

	router := newCaptureRouter()
	if err := instance.Register(router); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if len(router.rules) != 2 || router.rules[0].ID != "daily.moyu" || router.rules[1].ID != "daily.news" {
		t.Fatalf("rules = %+v", router.rules)
	}
	if !moyuRe.MatchString("#摸鱼") || !moyuRe.MatchString("#摸鱼日历") || moyuRe.MatchString("#摸鱼日历x") {
		t.Fatal("moyu anchored pattern is wrong")
	}
	if !newsRe.MatchString("#60s日报") || !newsRe.MatchString("#今日新闻") || !newsRe.MatchString("#真寻日报") ||
		!newsRe.MatchString("#60S日报") || newsRe.MatchString("#今日新闻x") {
		t.Fatal("news anchored pattern is wrong")
	}
	if len(router.tasks) != 1 || router.tasks[0].ID != pushTaskID || router.tasks[0].Every != time.Minute {
		t.Fatalf("tasks = %+v", router.tasks)
	}
}

func TestManualCommandsReturnImages(t *testing.T) {
	cases := []struct {
		name        string
		command     string
		contentType string
		body        []byte
	}{
		{name: "moyu-short-png", command: "#摸鱼", contentType: "image/png", body: pngFixture()},
		{name: "moyu-long-png", command: "#摸鱼日历", contentType: "image/png", body: pngFixture()},
		{name: "news-60s-jpeg", command: "#60s日报", contentType: "image/jpeg", body: jpegFixture()},
		{name: "news-today-jpeg", command: "#今日新闻", contentType: "image/jpeg", body: jpegFixture()},
		{name: "news-zhenxun-gif", command: "#真寻日报", contentType: "image/gif", body: gifFixture()},
		{name: "news-upper-webp", command: "#60S日报", contentType: "image/webp", body: webpFixture()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, transport := newDailyTLSServer(t, func(writer http.ResponseWriter, request *http.Request) {
				writer.Header().Set("Content-Type", tc.contentType)
				_, _ = writer.Write(tc.body)
			})
			_ = server
			clock := &testClock{now: time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)}
			instance := newDailyPlugin(t, transport, clock, nil)
			sender := &captureSender{}
			ctx := messageContext(sender, newTestStore(clock.Now), tc.command, map[string]any{})
			result, err := instance.handleCommand(context.Background(), ctx)
			if err != nil || result != sdk.Stop {
				t.Fatalf("handleCommand = %v, %v", result, err)
			}
			sent := sender.sent()
			if len(sent) != 1 || sent[0].MessageType != "group" {
				t.Fatalf("sent = %#v", sent)
			}
			got := decodeImageSegment(t, sent[0])
			if !bytes.Equal(got, tc.body) {
				t.Fatalf("image bytes = %x, want %x", got, tc.body)
			}
		})
	}
}

func TestManualCommandFallbackPaths(t *testing.T) {
	run := func(t *testing.T, handler http.HandlerFunc, command string, values map[string]any, configure func(*Options)) string {
		t.Helper()
		clock := &testClock{now: time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)}
		_, transport := newDailyTLSServer(t, handler)
		instance := newDailyPlugin(t, transport, clock, configure)
		sender := &captureSender{}
		store := newTestStore(clock.Now)
		ctx := messageContext(sender, store, command, values)
		result, err := instance.handleCommand(context.Background(), ctx)
		if err != nil || result != sdk.Stop {
			t.Fatalf("handleCommand = %v, %v", result, err)
		}
		sent := sender.sent()
		if len(sent) != 1 || len(sent[0].Message) != 1 || sent[0].Message[0].Type != "text" {
			t.Fatalf("fallback sent = %#v", sent)
		}
		return outgoingText(sent[0])
	}

	t.Run("non-image content type", func(t *testing.T) {
		text := run(t, func(writer http.ResponseWriter, _ *http.Request) {
			writer.Header().Set("Content-Type", "text/html")
			_, _ = writer.Write(pngFixture())
		}, "#摸鱼", nil, nil)
		if !strings.Contains(text, "摸鱼日历") || !strings.Contains(text, defaultMoyuURL) {
			t.Fatalf("fallback text = %q", text)
		}
	})

	t.Run("spoofed image content type", func(t *testing.T) {
		text := run(t, func(writer http.ResponseWriter, _ *http.Request) {
			writer.Header().Set("Content-Type", "image/png")
			_, _ = writer.Write([]byte("not an image"))
		}, "#摸鱼日历", nil, nil)
		if !strings.Contains(text, defaultMoyuURL) {
			t.Fatalf("fallback text = %q", text)
		}
	})

	t.Run("oversized image", func(t *testing.T) {
		oversized := append(pngFixture(), bytes.Repeat([]byte{'x'}, (1<<20)+1)...)
		text := run(t, func(writer http.ResponseWriter, _ *http.Request) {
			writer.Header().Set("Content-Type", "image/png")
			_, _ = writer.Write(oversized)
		}, "#60s日报", map[string]any{"max_image_mb": 1}, nil)
		if !strings.Contains(text, "60s日报") || !strings.Contains(text, defaultNewsURL) {
			t.Fatalf("fallback text = %q", text)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		blocking := make(chan struct{})
		defer close(blocking)
		clock := &testClock{now: time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)}
		_, transport := newDailyTLSServer(t, func(writer http.ResponseWriter, request *http.Request) {
			select {
			case <-request.Context().Done():
			case <-blocking:
			}
		})
		instance := newDailyPlugin(t, transport, clock, func(options *Options) {
			options.FetchTimeout = 80 * time.Millisecond
		})
		sender := &captureSender{}
		ctx := messageContext(sender, newTestStore(clock.Now), "#摸鱼", nil)
		start := time.Now()
		result, err := instance.handleCommand(context.Background(), ctx)
		if err != nil || result != sdk.Stop {
			t.Fatalf("timeout handle = %v, %v", result, err)
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("timeout fallback took %v", elapsed)
		}
		sent := sender.sent()
		if len(sent) != 1 || sent[0].Message[0].Type != "text" || !strings.Contains(outgoingText(sent[0]), defaultMoyuURL) {
			t.Fatalf("timeout fallback = %#v", sent)
		}
	})

	t.Run("non-200 status", func(t *testing.T) {
		text := run(t, func(writer http.ResponseWriter, _ *http.Request) {
			writer.WriteHeader(http.StatusBadGateway)
		}, "#今日新闻", nil, nil)
		if !strings.Contains(text, defaultNewsURL) {
			t.Fatalf("fallback text = %q", text)
		}
	})
}

func TestNewsBackupSourceOrder(t *testing.T) {
	var primaryCalls, backupCalls atomic.Int32
	_, transport := newDailyTLSServer(t, func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/news-primary":
			primaryCalls.Add(1)
			writer.Header().Set("Content-Type", "text/html")
			_, _ = writer.Write(pngFixture())
		case "/news-backup":
			backupCalls.Add(1)
			writer.Header().Set("Content-Type", "image/jpeg")
			_, _ = writer.Write(jpegFixture())
		default:
			http.NotFound(writer, request)
		}
	})
	clock := &testClock{now: time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)}
	instance := newDailyPlugin(t, transport, clock, func(options *Options) {
		options.NewsSources = []string{
			"https://daily.example.com/news-primary",
			"https://daily.example.com/news-backup",
		}
	})
	sender := &captureSender{}
	ctx := messageContext(sender, newTestStore(clock.Now), "#今日新闻", nil)
	if result, err := instance.handleCommand(context.Background(), ctx); err != nil || result != sdk.Stop {
		t.Fatalf("backup source = %v, %v", result, err)
	}
	if primaryCalls.Load() != 1 || backupCalls.Load() != 1 {
		t.Fatalf("source calls = primary %d backup %d", primaryCalls.Load(), backupCalls.Load())
	}
	sent := sender.sent()
	if len(sent) != 1 || !bytes.Equal(decodeImageSegment(t, sent[0]), jpegFixture()) {
		t.Fatalf("backup source sent = %#v", sent)
	}
}

func TestManualCommandDisabledAndHigherPriority(t *testing.T) {
	clock := &testClock{now: time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)}
	var calls atomic.Int32
	_, transport := newDailyTLSServer(t, func(writer http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		writer.Header().Set("Content-Type", "image/png")
		_, _ = writer.Write(pngFixture())
	})
	instance := newDailyPlugin(t, transport, clock, nil)

	disabledCases := []struct {
		command string
		values  map[string]any
	}{
		{"#摸鱼", map[string]any{"enabled": false}},
		{"#摸鱼", map[string]any{"moyu_enabled": false}},
		{"#60s日报", map[string]any{"news_enabled": false}},
	}
	for _, tc := range disabledCases {
		sender := &captureSender{}
		ctx := messageContext(sender, newTestStore(clock.Now), tc.command, tc.values)
		result, err := instance.handleCommand(context.Background(), ctx)
		if err != nil || result != sdk.Next || sender.count() != 0 {
			t.Fatalf("disabled %q = %v %v sent=%d", tc.command, result, err, sender.count())
		}
	}

	sender := &captureSender{}
	ctx := messageContext(sender, newTestStore(clock.Now), "#摸鱼", nil)
	ctx.Commands = fixedHigherPriorityArbiter{claimed: true}
	result, err := instance.handleCommand(context.Background(), ctx)
	if err != nil || result != sdk.Next || sender.count() != 0 || calls.Load() != 0 {
		t.Fatalf("higher priority = %v %v sent=%d calls=%d", result, err, sender.count(), calls.Load())
	}

	sender = &captureSender{}
	ctx = messageContext(sender, newTestStore(clock.Now), "#今日番剧", nil)
	result, err = instance.handleCommand(context.Background(), ctx)
	if err != nil || result != sdk.Next || sender.count() != 0 || calls.Load() != 0 {
		t.Fatalf("other command = %v %v sent=%d calls=%d", result, err, sender.count(), calls.Load())
	}
}

type fixedHigherPriorityArbiter struct{ claimed bool }

func (a fixedHigherPriorityArbiter) ClaimsText(string) bool           { return a.claimed }
func (a fixedHigherPriorityArbiter) ClaimsLiteral(string) bool        { return a.claimed }
func (a fixedHigherPriorityArbiter) ClaimsHigherPriority(string) bool { return a.claimed }

func TestManualRedirectPolicy(t *testing.T) {
	t.Run("same-host redirect succeeds", func(t *testing.T) {
		var requests atomic.Int32
		_, transport := newDailyTLSServer(t, func(writer http.ResponseWriter, request *http.Request) {
			requests.Add(1)
			if request.URL.Path == "/moyu" {
				http.Redirect(writer, request, "/moyu-final", http.StatusFound)
				return
			}
			if request.URL.Path == "/moyu-final" {
				writer.Header().Set("Content-Type", "image/png")
				_, _ = writer.Write(pngFixture())
				return
			}
			http.NotFound(writer, request)
		})
		clock := &testClock{now: time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)}
		instance := newDailyPlugin(t, transport, clock, nil)
		sender := &captureSender{}
		ctx := messageContext(sender, newTestStore(clock.Now), "#摸鱼", nil)
		if result, err := instance.handleCommand(context.Background(), ctx); err != nil || result != sdk.Stop {
			t.Fatalf("redirect success = %v, %v", result, err)
		}
		if requests.Load() != 2 || sender.count() != 1 || len(sender.sent()[0].Message) != 1 || sender.sent()[0].Message[0].Type != "image" {
			t.Fatalf("requests=%d sent=%#v", requests.Load(), sender.sent())
		}
	})

	for _, target := range []string{
		"https://evil.example/moyu",
		"https://127.0.0.1/moyu",
		"https://10.0.0.1/moyu",
	} {
		t.Run("reject redirect "+target, func(t *testing.T) {
			var requests atomic.Int32
			_, transport := newDailyTLSServer(t, func(writer http.ResponseWriter, request *http.Request) {
				requests.Add(1)
				http.Redirect(writer, request, target, http.StatusFound)
			})
			clock := &testClock{now: time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)}
			instance := newDailyPlugin(t, transport, clock, nil)
			sender := &captureSender{}
			ctx := messageContext(sender, newTestStore(clock.Now), "#摸鱼", nil)
			result, err := instance.handleCommand(context.Background(), ctx)
			if err != nil || result != sdk.Stop {
				t.Fatalf("redirect fallback = %v, %v", result, err)
			}
			if requests.Load() != 1 {
				t.Fatalf("redirect target was followed: requests=%d", requests.Load())
			}
			sent := sender.sent()
			if len(sent) != 1 || sent[0].Message[0].Type != "text" || !strings.Contains(outgoingText(sent[0]), defaultMoyuURL) {
				t.Fatalf("redirect fallback sent = %#v", sent)
			}
		})
	}

	t.Run("direct private source rejected", func(t *testing.T) {
		var requests atomic.Int32
		_, transport := newDailyTLSServer(t, func(writer http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			writer.Header().Set("Content-Type", "image/png")
			_, _ = writer.Write(pngFixture())
		})
		clock := &testClock{now: time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)}
		instance := newDailyPlugin(t, transport, clock, func(options *Options) {
			options.MoyuSources = []string{"https://127.0.0.1/moyu"}
		})
		sender := &captureSender{}
		ctx := messageContext(sender, newTestStore(clock.Now), "#摸鱼", nil)
		if result, err := instance.handleCommand(context.Background(), ctx); err != nil || result != sdk.Stop {
			t.Fatalf("private source fallback = %v, %v", result, err)
		}
		if requests.Load() != 0 {
			t.Fatalf("private source was dialed: %d", requests.Load())
		}
		if sent := sender.sent(); len(sent) != 1 || sent[0].Message[0].Type != "text" {
			t.Fatalf("private source sent = %#v", sent)
		}
	})
}

func TestURLPolicyAndIPClassification(t *testing.T) {
	allowed := map[string]struct{}{"daily.example.com": {}}
	if _, err := validateRequestURL("https://daily.example.com/moyu", allowed); err != nil {
		t.Fatalf("allowed URL rejected: %v", err)
	}
	for _, raw := range []string{
		"http://daily.example.com/moyu",
		"https://user@daily.example.com/moyu",
		"https://daily.example.com:8443/moyu",
		"https://evil.example/moyu",
		"https://127.0.0.1/moyu",
	} {
		if _, err := validateRequestURL(raw, allowed); err == nil {
			t.Fatalf("URL %q accepted", raw)
		}
	}
	if _, err := validateRequestURL("https://127.0.0.1/moyu", map[string]struct{}{"127.0.0.1": {}}); err == nil {
		t.Fatal("private literal accepted even when listed")
	}
	for _, raw := range []string{"127.0.0.1", "10.0.0.1", "172.16.1.1", "192.168.1.1", "169.254.1.1", "100.64.0.1", "::1", "fc00::1", "fe80::1"} {
		parsed := net.ParseIP(raw)
		if parsed == nil || isPublicIP(parsed) {
			t.Fatalf("isPublicIP(%q) = true, want false", raw)
		}
	}
	if !isPublicIP(net.ParseIP("8.8.8.8")) || !isPublicIP(net.ParseIP("2606:4700:4700::1111")) {
		t.Fatal("public IP classified as private")
	}
	if !isPrivateOrLoopbackHost("localhost") || isPrivateOrLoopbackHost("daily.example.com") {
		t.Fatal("host classification wrong")
	}
}

func TestDailyCacheMemoryKVAndDayRollover(t *testing.T) {
	var requests atomic.Int32
	_, transport := newDailyTLSServer(t, func(writer http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		writer.Header().Set("Content-Type", "image/png")
		_, _ = writer.Write(pngFixture())
	})
	clock := &testClock{now: time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)}
	store := newTestStore(clock.Now)
	first := newDailyPlugin(t, transport, clock, nil)

	call := func(instance *plugin, command string, values map[string]any) {
		t.Helper()
		sender := &captureSender{}
		ctx := messageContext(sender, store, command, values)
		result, err := instance.handleCommand(context.Background(), ctx)
		if err != nil || result != sdk.Stop {
			t.Fatalf("handle = %v, %v", result, err)
		}
		sent := sender.sent()
		if len(sent) != 1 || len(sent[0].Message) != 1 || sent[0].Message[0].Type != "image" {
			t.Fatalf("reply = %#v", sent)
		}
	}

	call(first, "#摸鱼", nil)
	call(first, "#摸鱼", nil)
	if requests.Load() != 1 {
		t.Fatalf("memory cache requests = %d, want 1", requests.Load())
	}
	key := cacheKey("2026-12-17", "moyu")
	if !store.has(key) || store.ttl(key) != 30*time.Minute {
		t.Fatalf("KV cache missing or ttl wrong: has=%v ttl=%v", store.has(key), store.ttl(key))
	}

	second := newDailyPlugin(t, transport, clock, nil)
	call(second, "#摸鱼", nil)
	if requests.Load() != 1 {
		t.Fatalf("KV cache hit requested network: %d", requests.Load())
	}

	clock.advance(31 * time.Minute)
	call(first, "#摸鱼", nil)
	if requests.Load() != 2 {
		t.Fatalf("expired cache requests = %d, want 2", requests.Load())
	}

	clock.set(time.Date(2026, 12, 18, 10, 0, 0, 0, time.Local))
	call(first, "#摸鱼", nil)
	if requests.Load() != 3 {
		t.Fatalf("next-day requests = %d, want 3", requests.Load())
	}
	if !store.has(cacheKey("2026-12-18", "moyu")) {
		t.Fatal("next-day cache key missing")
	}

	// cache_minutes=0 disables cache reads/writes.
	noCacheRequests := requests.Load()
	call(first, "#摸鱼", map[string]any{"cache_minutes": 0})
	call(first, "#摸鱼", map[string]any{"cache_minutes": 0})
	if requests.Load() != noCacheRequests+2 {
		t.Fatalf("cache_minutes=0 requests = %d, want %d", requests.Load(), noCacheRequests+2)
	}
}

func TestManualConcurrentRequests(t *testing.T) {
	_, transport := newDailyTLSServer(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "image/png")
		if strings.Contains(request.URL.Path, "news") {
			writer.Header().Set("Content-Type", "image/jpeg")
			_, _ = writer.Write(jpegFixture())
			return
		}
		_, _ = writer.Write(pngFixture())
	})
	clock := &testClock{now: time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)}
	store := newTestStore(clock.Now)
	instance := newDailyPlugin(t, transport, clock, nil)
	const workers = 16
	var wait sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			command := "#摸鱼"
			if index%2 == 1 {
				command = "#60s日报"
			}
			sender := &captureSender{}
			ctx := messageContext(sender, store, command, map[string]any{"cache_minutes": 30})
			result, err := instance.handleCommand(context.Background(), ctx)
			if err != nil {
				errs <- err
				return
			}
			if result != sdk.Stop {
				errs <- fmt.Errorf("worker %d result %v", index, result)
				return
			}
			sent := sender.sent()
			if len(sent) != 1 || len(sent[0].Message) != 1 || sent[0].Message[0].Type != "image" {
				errs <- fmt.Errorf("worker %d reply %#v", index, sent)
			}
		}(i)
	}
	wait.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

func TestScheduledPushTimingDedupeAndDayChange(t *testing.T) {
	clock := &testClock{now: time.Date(2026, 12, 17, 8, 59, 0, 0, time.Local)}
	var moyuCalls, newsCalls, calendarCalls atomic.Int32
	_, transport := newDailyTLSServer(t, func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/moyu":
			moyuCalls.Add(1)
			writer.Header().Set("Content-Type", "image/png")
			_, _ = writer.Write(pngFixture())
		case "/news":
			newsCalls.Add(1)
			writer.Header().Set("Content-Type", "image/jpeg")
			_, _ = writer.Write(jpegFixture())
		case "/calendar":
			calendarCalls.Add(1)
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write(calendarFixture(clock.Now()))
		default:
			http.NotFound(writer, request)
		}
	})
	store := newTestStore(clock.Now)
	instance := newDailyPlugin(t, transport, clock, nil)
	router := newCaptureRouter()
	if err := instance.Register(router); err != nil {
		t.Fatal(err)
	}
	push := router.funcs[pushTaskID]
	if push == nil {
		t.Fatal("push task not registered")
	}
	sender := &captureSender{}
	values := map[string]any{
		"push_groups": []string{"1001", "1002"},
		"push_time":   "09:00",
	}
	task := taskContext(sender, store, values)

	if err := push(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if sender.count() != 0 || store.has(pushKey("2026-12-17", 1001, "moyu")) {
		t.Fatalf("premature push: sent=%d", sender.count())
	}

	clock.set(time.Date(2026, 12, 17, 9, 0, 0, 0, time.Local))
	if err := push(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	sent := sender.sent()
	if len(sent) != 6 {
		t.Fatalf("push sent %d messages, want 6", len(sent))
	}
	for _, group := range []int64{1001, 1002} {
		for _, kind := range []string{"moyu", "news", "bangumi"} {
			key := pushKey("2026-12-17", group, kind)
			if !store.has(key) || store.count(key) != 1 {
				t.Fatalf("push key %q missing or SetNX attempts = %d", key, store.count(key))
			}
			if ttl := store.ttl(key); ttl <= 0 || ttl > 24*time.Hour {
				t.Fatalf("push key %q ttl = %v", key, ttl)
			}
		}
	}
	wantTitle := fmt.Sprintf("测试番剧%d", todayWeekdayID(clock.Now()))
	for i, out := range sent {
		group := int64(1001)
		if i >= 3 {
			group = 1002
		}
		if out.MessageType != "group" || out.GroupID != group {
			t.Fatalf("message %d target = %+v", i, out)
		}
		switch i % 3 {
		case 0:
			if !bytes.Equal(decodeImageSegment(t, out), pngFixture()) {
				t.Fatalf("message %d not PNG", i)
			}
		case 1:
			if !bytes.Equal(decodeImageSegment(t, out), jpegFixture()) {
				t.Fatalf("message %d not JPEG", i)
			}
		case 2:
			text := outgoingText(out)
			for _, want := range []string{"今日番剧", wantTitle, "评分 8.2", defaultBangumiURL} {
				if !strings.Contains(text, want) {
					t.Fatalf("bangumi text missing %q: %q", want, text)
				}
			}
		}
	}
	if moyuCalls.Load() != 1 || newsCalls.Load() != 1 || calendarCalls.Load() != 1 {
		t.Fatalf("push fetch calls = moyu %d news %d calendar %d", moyuCalls.Load(), newsCalls.Load(), calendarCalls.Load())
	}

	clock.set(time.Date(2026, 12, 17, 9, 1, 0, 0, time.Local))
	if err := push(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if sender.count() != 6 || moyuCalls.Load() != 1 || newsCalls.Load() != 1 || calendarCalls.Load() != 1 {
		t.Fatalf("same-day duplicate push: sent=%d calls=%d/%d/%d", sender.count(), moyuCalls.Load(), newsCalls.Load(), calendarCalls.Load())
	}

	clock.set(time.Date(2026, 12, 18, 9, 0, 0, 0, time.Local))
	if err := push(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if sender.count() != 12 {
		t.Fatalf("next-day push sent %d total, want 12", sender.count())
	}
	if !store.has(pushKey("2026-12-18", 1001, "bangumi")) {
		t.Fatal("next-day push key missing")
	}
}

func TestPushSwitchesAndConcurrentDedupe(t *testing.T) {
	clock := &testClock{now: time.Date(2026, 12, 17, 9, 0, 0, 0, time.Local)}
	_, transport := newDailyTLSServer(t, func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/moyu":
			writer.Header().Set("Content-Type", "image/png")
			_, _ = writer.Write(pngFixture())
		case "/news":
			writer.Header().Set("Content-Type", "image/jpeg")
			_, _ = writer.Write(jpegFixture())
		case "/calendar":
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write(calendarFixture(clock.Now()))
		default:
			http.NotFound(writer, request)
		}
	})

	t.Run("disabled switch suppresses kind", func(t *testing.T) {
		store := newTestStore(clock.Now)
		instance := newDailyPlugin(t, transport, clock, nil)
		sender := &captureSender{}
		values := map[string]any{
			"push_groups":          []string{"1001"},
			"bangumi_push_enabled": false,
		}
		if err := instance.pushTask(context.Background(), taskContext(sender, store, values)); err != nil {
			t.Fatal(err)
		}
		if sender.count() != 2 || store.has(pushKey("2026-12-17", 1001, "bangumi")) {
			t.Fatalf("disabled bangumi push sent=%d", sender.count())
		}
	})

	t.Run("concurrent task calls dedupe via SetNX", func(t *testing.T) {
		store := newTestStore(clock.Now)
		instance := newDailyPlugin(t, transport, clock, nil)
		sender := &captureSender{}
		values := map[string]any{"push_groups": []string{"1001", "1002"}}
		const workers = 6
		var wait sync.WaitGroup
		errs := make(chan error, workers)
		for i := 0; i < workers; i++ {
			wait.Add(1)
			go func() {
				defer wait.Done()
				if err := instance.pushTask(context.Background(), taskContext(sender, store, values)); err != nil {
					errs <- err
				}
			}()
		}
		wait.Wait()
		close(errs)
		for err := range errs {
			t.Fatal(err)
		}
		if sender.count() != 6 {
			t.Fatalf("concurrent push sent %d messages, want 6", sender.count())
		}
		for _, group := range []int64{1001, 1002} {
			for _, kind := range []string{"moyu", "news", "bangumi"} {
				key := pushKey("2026-12-17", group, kind)
				if store.count(key) == 0 || !store.has(key) {
					t.Fatalf("key %q not claimed", key)
				}
			}
		}
	})
}

func TestPushFailureReleasesKeyAndBangumiFallback(t *testing.T) {
	clock := &testClock{now: time.Date(2026, 12, 17, 9, 0, 0, 0, time.Local)}
	_, transport := newDailyTLSServer(t, func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/moyu", "/news":
			writer.Header().Set("Content-Type", "image/png")
			_, _ = writer.Write(pngFixture())
		case "/calendar":
			writer.Header().Set("Content-Type", "text/plain")
			_, _ = writer.Write([]byte("not json"))
		default:
			http.NotFound(writer, request)
		}
	})
	store := newTestStore(clock.Now)
	instance := newDailyPlugin(t, transport, clock, nil)
	sender := &captureSender{fail: errSendFailed}
	values := map[string]any{"push_groups": []string{"1001"}}
	if err := instance.pushTask(context.Background(), taskContext(sender, store, values)); err != nil {
		t.Fatal(err)
	}
	if sender.count() != 0 {
		t.Fatalf("failing sender received %d", sender.count())
	}
	// Failed sends release their claims so the next minute can retry.
	for _, kind := range []string{"moyu", "news", "bangumi"} {
		if store.has(pushKey("2026-12-17", 1001, kind)) {
			t.Fatalf("failed send left key %q", pushKey("2026-12-17", 1001, kind))
		}
	}

	// Bangumi failure still pushes a plain-text fallback with the official link.
	sender = &captureSender{}
	if err := instance.pushTask(context.Background(), taskContext(sender, store, map[string]any{
		"push_groups": []string{"1001"}, "moyu_enabled": false, "news_enabled": false,
	})); err != nil {
		t.Fatal(err)
	}
	sent := sender.sent()
	if len(sent) != 1 || sent[0].Message[0].Type != "text" || !strings.Contains(outgoingText(sent[0]), defaultBangumiURL) {
		t.Fatalf("bangumi fallback = %#v", sent)
	}
}

func TestParseBangumiCalendar(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)
	text, err := parseBangumiCalendar(calendarFixture(now), now)
	if err != nil {
		t.Fatal(err)
	}
	wantTitle := fmt.Sprintf("测试番剧%d", todayWeekdayID(now))
	for _, want := range []string{"今日番剧", "12-17", wantTitle, "评分 8.2", "共 2 部", defaultBangumiURL} {
		if !strings.Contains(text, want) {
			t.Fatalf("digest missing %q: %q", want, text)
		}
	}
	if _, err := parseBangumiCalendar([]byte("{not json"), now); err == nil {
		t.Fatal("invalid JSON accepted")
	}
	empty, err := parseBangumiCalendar([]byte(`[]`), now)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(empty, "暂无番剧") || !strings.Contains(empty, defaultBangumiURL) {
		t.Fatalf("empty digest = %q", empty)
	}
}
