package plugin

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/rconsole"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/webpage"
)

type failingRoundTripper struct {
	calls *atomic.Int64
}

func (f failingRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	f.calls.Add(1)
	return nil, io.ErrUnexpectedEOF
}

func integrationPNG(t *testing.T) []byte {
	t.Helper()
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

// TestWebpageWinsPassiveRconsoleLinksByPriority proves the five passive link
// entries yield to a higher-priority owner through the public arbitration
// interface. Registering rconsole first makes registration order adversarial;
// descriptor priority still puts webpage's screenshot rule earlier.
func TestWebpageWinsPassiveRconsoleLinksByPriority(t *testing.T) {
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		"webpage": {Defaults: map[string]any{
			"enabled": true, "master_only": false, "cooldown_seconds": 0,
			"always_browser_on_parse": true, "screenshot_timeout_seconds": 1,
		}},
		"webpage.auto": {Defaults: map[string]any{
			"enabled": true, "master_only": false, "cooldown_seconds": 0,
			"dedup_seconds": 0, "always_browser_on_parse": true,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var networkCalls atomic.Int64
	failingClient := &http.Client{Transport: failingRoundTripper{calls: &networkCalls}}
	sender := &sequenceSender{}
	manager := NewWithOptions(
		sender,
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		Options{
			Config: registry,
			Webpage: &fakeWebpage{result: sdk.WebpageResult{
				URL: "https://example.com/", FinalURL: "https://example.com/", Title: "网页",
				StatusCode: 200, Screenshot: integrationPNG(t),
			}},
		},
	)
	if err := manager.Register(&priorityProbePlugin{}); err != nil {
		t.Fatalf("register priority probe: %v", err)
	}
	if err := manager.Register(rconsole.New(rconsole.Options{
		Logger:             slog.New(slog.NewTextHandler(io.Discard, nil)),
		HTTPClient:         failingClient,
		DouyinHTTPClient:   failingClient,
		MiyousheHTTPClient: failingClient,
	})); err != nil {
		t.Fatalf("register rconsole: %v", err)
	}
	if err := manager.Register(webpage.New(webpage.Options{})); err != nil {
		t.Fatalf("register webpage: %v", err)
	}
	if err := manager.Register(webpage.NewAuto(webpage.Options{})); err != nil {
		t.Fatalf("register webpage.auto: %v", err)
	}
	startManager(t, manager)

	links := []string{
		"#网页截图 https://www.bilibili.com/video/BV1xx411c7mD",
		"#网页截图 https://v.douyin.com/abc123/",
		"#网页截图 https://www.xiaoheihe.cn/bbs/link/197821301",
		"#网页截图 https://www.miyoushe.com/ys/article/58931234",
		"#网页截图 https://www.xiaohongshu.com/explore/64f0c8a1000000001203d4e5?xsec_token=t1",
	}
	for _, link := range links {
		if err := manager.HandleEvent(context.Background(), &event.Event{
			PostType: "message", MessageType: "private", SelfID: 10001, UserID: 20002,
			Message: []message.Segment{message.Text(link)},
		}); err != nil {
			t.Fatalf("HandleEvent(%q): %v", link, err)
		}
	}
	if got := networkCalls.Load(); got != 0 {
		t.Fatalf("rconsole made %d network calls instead of yielding", got)
	}
	texts := sender.texts()
	if len(texts) != len(links) {
		t.Fatalf("replies = %d (%v), want exactly %d webpage replies", len(texts), texts, len(links))
	}
	for _, text := range texts {
		if !bytes.Contains([]byte(text), []byte("网页截图")) {
			t.Fatalf("unexpected non-webpage reply: %q", text)
		}
	}

	// A bare link has no higher-priority owner: rconsole must still enter its
	// normal handler. The failing transport makes the metadata call return an
	// explicit fallback reply instead of reaching a real platform API.
	if err := manager.HandleEvent(context.Background(), &event.Event{
		PostType: "message", MessageType: "private", SelfID: 10001, UserID: 20002,
		Message: []message.Segment{message.Text("https://www.bilibili.com/video/BV1xx411c7mD")},
	}); err != nil {
		t.Fatalf("HandleEvent(bare link): %v", err)
	}
	if got := networkCalls.Load(); got == 0 {
		t.Fatal("bare link did not reach rconsole")
	}
	texts = sender.texts()
	if len(texts) != len(links)+1 || !bytes.Contains([]byte(texts[len(texts)-1]), []byte("B站视频解析失败")) {
		t.Fatalf("bare-link replies = %d (%v), want one rconsole fallback", len(texts), texts)
	}

	// All five passive platform entries must keep the bare link. webpage.auto
	// sees the same text but claims no priority over rconsole, so every event
	// produces exactly one rconsole fallback and no automatic webpage reply.
	beforeRconsole := networkCalls.Load()
	for _, link := range []string{
		"https://v.douyin.com/abc123/",
		"https://www.xiaoheihe.cn/bbs/link/197821301",
		"https://www.miyoushe.com/ys/article/58931234",
		"https://www.xiaohongshu.com/explore/64f0c8a1000000001203d4e5?xsec_token=t1",
	} {
		if err := manager.HandleEvent(context.Background(), &event.Event{
			PostType: "message", MessageType: "private", SelfID: 10001, UserID: 20002,
			Message: []message.Segment{message.Text(link)},
		}); err != nil {
			t.Fatalf("HandleEvent(%q): %v", link, err)
		}
	}
	if got := networkCalls.Load(); got <= beforeRconsole {
		t.Fatal("passive platform links did not reach rconsole")
	}
	texts = sender.texts()
	if len(texts) != len(links)+5 {
		t.Fatalf("after passive links replies = %d (%v), want one rconsole fallback each", len(texts), texts)
	}
	for _, text := range texts[len(links)+1:] {
		if bytes.Contains([]byte(text), []byte("网页解析")) {
			t.Fatalf("webpage.auto double-replied to a passive platform link: %q", text)
		}
	}

	// A generic bare link has no rconsole pattern: webpage.auto is the only
	// owner and must produce exactly one automatic parse reply without network.
	beforeAuto := networkCalls.Load()
	if err := manager.HandleEvent(context.Background(), &event.Event{
		PostType: "message", MessageType: "private", SelfID: 10001, UserID: 20003,
		Message: []message.Segment{message.Text("帮我看下 https://example.com/hello ，谢谢")},
	}); err != nil {
		t.Fatalf("HandleEvent(auto link): %v", err)
	}
	if got := networkCalls.Load(); got != beforeAuto {
		t.Fatalf("webpage.auto used the rconsole transport: %d -> %d", beforeAuto, got)
	}
	texts = sender.texts()
	if len(texts) != len(links)+6 || !bytes.Contains([]byte(texts[len(texts)-1]), []byte("网页解析：网页")) {
		t.Fatalf("auto replies = %d (%v), want one webpage.auto reply", len(texts), texts)
	}

	// Explicit commands still win: #解析网页 and a distinct high-priority
	// command each produce one reply, not an extra automatic parse.
	explicitBefore := len(sender.texts())
	for _, text := range []string{
		"#解析网页 https://example.com/article",
		"#仲裁探针 https://example.com/song",
	} {
		if err := manager.HandleEvent(context.Background(), &event.Event{
			PostType: "message", MessageType: "private", SelfID: 10001, UserID: 20003,
			Message: []message.Segment{message.Text(text)},
		}); err != nil {
			t.Fatalf("HandleEvent(%q): %v", text, err)
		}
	}
	texts = sender.texts()
	if len(texts) != explicitBefore+2 {
		t.Fatalf("explicit replies = %d (%v), want exactly two", len(texts), texts)
	}
	if !bytes.Contains([]byte(texts[len(texts)-2]), []byte("网页解析：网页")) ||
		!bytes.Contains([]byte(texts[len(texts)-1]), []byte("仲裁接管")) {
		t.Fatalf("explicit reply order = %v", texts[len(texts)-2:])
	}
}

// priorityProbePlugin is a lower-number/higher-priority owner used to prove the
// passive slice yields to a command outside webpage and rconsole.
type priorityProbePlugin struct{}

func (*priorityProbePlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID: "probe.song", Version: "1", Priority: 100, Description: "arbitration probe",
		Events: []string{"message"}, Capabilities: []sdk.Capability{sdk.CapabilityMessages},
	}
}

func (*priorityProbePlugin) Register(router sdk.Router) error {
	return router.Rule(sdk.Rule{
		ID: "probe.song", Event: "message", Pattern: `^#仲裁探针\s+https?://\S+$`, Description: "arbitration probe",
	}, func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
		_, err := c.Reply(ctx, sdk.Text("仲裁接管"))
		return sdk.Stop, err
	})
}

func (*priorityProbePlugin) Start(context.Context) error { return nil }
func (*priorityProbePlugin) Stop(context.Context) error  { return nil }
