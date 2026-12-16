package logier

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type helpCardFakeRenderer struct {
	calls   atomic.Int32
	block   chan struct{}
	started chan struct{}
	once    sync.Once
	outcome sdk.RenderOutcome
}

func (f *helpCardFakeRenderer) Render(context.Context, sdk.RenderRequest) (sdk.RenderImage, error) {
	return sdk.RenderImage{}, nil
}

func (f *helpCardFakeRenderer) RenderWithFallback(ctx context.Context, _ sdk.RenderRequest) sdk.RenderOutcome {
	f.calls.Add(1)
	if f.started != nil {
		f.once.Do(func() { close(f.started) })
	}
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return sdk.RenderOutcome{Text: "渲染取消"}
		}
	}
	return f.outcome
}

func newHelpCardTestPlugin(t *testing.T) *helpPlugin {
	t.Helper()
	plugin, ok := NewHelp(HelpOptions{
		Active: helpActiveMap{"demo.plugin": true},
		Catalog: []HelpGroup{{
			Name: "演示",
			Items: []HelpItem{{
				Title: "演示指令", Desc: "只读帮助卡片", PluginID: "demo.plugin",
			}},
		}},
	}).(*helpPlugin)
	if !ok {
		t.Fatal("NewHelp did not return *helpPlugin")
	}
	if err := plugin.Start(context.Background()); err != nil {
		t.Fatalf("start help plugin: %v", err)
	}
	t.Cleanup(func() { _ = plugin.Stop(context.Background()) })
	return plugin
}

func helpCardTestContext(renderer sdk.Renderer) *sdk.Context {
	return &sdk.Context{
		Event: &sdk.Event{
			PostType: "message", MessageType: "private", SelfID: 1001, UserID: 2002,
			Message: []sdk.Segment{sdk.Text("音无帮助")},
		},
		Render:  renderer,
		Runtime: sdk.RuntimeContext{AccountID: 1001},
	}
}

func TestHelpRenderCardReusesCacheAndSingleFlight(t *testing.T) {
	renderer := &helpCardFakeRenderer{
		block:   make(chan struct{}),
		started: make(chan struct{}),
		outcome: sdk.RenderOutcome{Image: &sdk.RenderImage{Data: []byte("help-png"), Format: "png"}},
	}
	plugin := newHelpCardTestPlugin(t)
	ctx := helpCardTestContext(renderer)

	type result struct {
		card HelpCardResult
		err  error
	}
	results := make(chan result, 2)
	for i := 0; i < 2; i++ {
		go func() {
			card, err := plugin.RenderCard(context.Background(), ctx)
			results <- result{card: card, err: err}
		}()
	}
	select {
	case <-renderer.started:
	case <-time.After(2 * time.Second):
		t.Fatal("render did not start")
	}
	close(renderer.block)
	for i := 0; i < 2; i++ {
		select {
		case got := <-results:
			if got.err != nil || len(got.card.Image) == 0 {
				t.Fatalf("render result = %+v, err = %v", got.card, got.err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("render did not finish")
		}
	}
	if got := renderer.calls.Load(); got != 1 {
		t.Fatalf("render calls = %d, want 1", got)
	}

	cached, err := plugin.RenderCard(context.Background(), ctx)
	if err != nil || len(cached.Image) == 0 || !cached.Cached {
		t.Fatalf("cached render = %+v, err = %v", cached, err)
	}
	if got := renderer.calls.Load(); got != 1 {
		t.Fatalf("cached render calls = %d, want 1", got)
	}
}

func TestHelpRenderCardFallsBackToText(t *testing.T) {
	renderer := &helpCardFakeRenderer{outcome: sdk.RenderOutcome{Text: "渲染服务未返回图片"}}
	plugin := newHelpCardTestPlugin(t)
	card, err := plugin.RenderCard(context.Background(), helpCardTestContext(renderer))
	if err != nil {
		t.Fatalf("fallback render: %v", err)
	}
	if len(card.Image) != 0 {
		t.Fatalf("fallback image = %d bytes", len(card.Image))
	}
	if !strings.Contains(card.Text, "音无帮助") || !strings.Contains(card.Text, "渲染服务未返回图片") {
		t.Fatalf("fallback text = %q", card.Text)
	}
	if card.Cached {
		t.Fatal("fallback marked as cached")
	}
}

func TestHelpRenderCardWithoutRendererFallsBackToText(t *testing.T) {
	plugin := newHelpCardTestPlugin(t)
	card, err := plugin.RenderCard(context.Background(), helpCardTestContext(nil))
	if err != nil {
		t.Fatalf("no-renderer fallback: %v", err)
	}
	if len(card.Image) != 0 {
		t.Fatalf("no-renderer image = %d bytes", len(card.Image))
	}
	if card.Reason != "渲染服务未配置" || !strings.Contains(card.Text, "渲染服务未配置") || !strings.Contains(card.Text, "音无帮助") {
		t.Fatalf("no-renderer result = %+v", card)
	}
	if card.Cached {
		t.Fatal("no-renderer fallback marked as cached")
	}
}
