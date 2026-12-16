package plugin

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// fakeRenderer is a stand-in for the core render backend. It records requests
// so tests can assert what the plugin asked for, and returns a fixed image,
// text, and error so both the success and fallback paths are reproducible.
type fakeRenderer struct {
	mu       sync.Mutex
	requests []sdk.RenderRequest
	image    sdk.RenderImage
	text     string
	err      error
	calls    int
}

func (f *fakeRenderer) Render(_ context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	f.record(request)
	if f.err != nil {
		return sdk.RenderImage{}, f.err
	}
	return f.image, nil
}

func (f *fakeRenderer) RenderWithFallback(_ context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	f.record(request)
	if f.err != nil {
		return sdk.RenderOutcome{Text: f.text, Err: f.err}
	}
	if f.text != "" || f.image.Data == nil {
		return sdk.RenderOutcome{Text: f.text}
	}
	image := f.image
	return sdk.RenderOutcome{Image: &image}
}

func (f *fakeRenderer) record(request sdk.RenderRequest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.requests = append(f.requests, request)
}

func (f *fakeRenderer) snapshot() []sdk.RenderRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sdk.RenderRequest(nil), f.requests...)
}

func renderTestManager(t *testing.T, backend sdk.Renderer) *Manager {
	t.Helper()
	return NewWithOptions(&fakeSender{}, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{Render: backend})
}

// 三层门控必须返回三个可区分的哨兵错误，且代次判断优先于能力判断。
func TestScopedRendererEnforcesCapabilityAvailabilityAndGeneration(t *testing.T) {
	t.Run("missing capability", func(t *testing.T) {
		manager := renderTestManager(t, &fakeRenderer{image: sdk.RenderImage{Data: []byte("png")}})
		var renderErr error
		var fallback sdk.RenderOutcome
		plugin := &fakePlugin{
			descriptor: sdk.Descriptor{ID: "no-render-capability", Version: "1"},
			rules: func(router sdk.Router) error {
				return router.Rule(sdk.Rule{ID: "any", Event: "message"}, func(_ context.Context, c *sdk.Context) (sdk.Result, error) {
					_, renderErr = c.Render.Render(context.Background(), sdk.RenderRequest{HTML: "<p>x</p>"})
					fallback = c.Render.RenderWithFallback(context.Background(), sdk.RenderRequest{HTML: "<p>x</p>"})
					return sdk.Stop, nil
				})
			},
		}
		if err := manager.Register(plugin); err != nil {
			t.Fatal(err)
		}
		startManager(t, manager)
		if err := manager.HandleEvent(context.Background(), queryTestEvent("hello")); err != nil {
			t.Fatal(err)
		}
		if !errors.Is(renderErr, sdk.ErrCapabilityRequired) {
			t.Fatalf("error = %v, want ErrCapabilityRequired", renderErr)
		}
		if fallback.Image != nil || !errors.Is(fallback.Err, sdk.ErrCapabilityRequired) || !strings.Contains(fallback.Text, "未声明渲染能力") {
			t.Fatalf("fallback = %+v, want readable capability text", fallback)
		}
	})

	t.Run("no backend", func(t *testing.T) {
		manager := renderTestManager(t, nil)
		var renderErr error
		var fallback sdk.RenderOutcome
		plugin := &fakePlugin{
			descriptor: sdk.Descriptor{ID: "no-render-backend", Version: "1", Capabilities: []sdk.Capability{sdk.CapabilityRender}},
			rules: func(router sdk.Router) error {
				return router.Rule(sdk.Rule{ID: "any", Event: "message"}, func(_ context.Context, c *sdk.Context) (sdk.Result, error) {
					_, renderErr = c.Render.Render(context.Background(), sdk.RenderRequest{HTML: "<p>x</p>"})
					fallback = c.Render.RenderWithFallback(context.Background(), sdk.RenderRequest{HTML: "<p>x</p>"})
					return sdk.Stop, nil
				})
			},
		}
		if err := manager.Register(plugin); err != nil {
			t.Fatal(err)
		}
		startManager(t, manager)
		if err := manager.HandleEvent(context.Background(), queryTestEvent("hello")); err != nil {
			t.Fatal(err)
		}
		if !errors.Is(renderErr, sdk.ErrRenderUnavailable) {
			t.Fatalf("error = %v, want ErrRenderUnavailable", renderErr)
		}
		if fallback.Image != nil || !errors.Is(fallback.Err, sdk.ErrRenderUnavailable) || !strings.Contains(fallback.Text, "未配置") {
			t.Fatalf("fallback = %+v, want readable unavailable text", fallback)
		}
	})

	t.Run("stopped generation wins over capability", func(t *testing.T) {
		manager := NewWithOptions(&fakeSender{}, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{})
		var captured sdk.Renderer
		plugin := &fakePlugin{
			descriptor: sdk.Descriptor{ID: "stopped-render", Version: "1"},
			rules: func(router sdk.Router) error {
				return router.Rule(sdk.Rule{ID: "any", Event: "message"}, func(_ context.Context, c *sdk.Context) (sdk.Result, error) {
					captured = c.Render
					return sdk.Stop, nil
				})
			},
		}
		if err := manager.Register(plugin); err != nil {
			t.Fatal(err)
		}
		if err := manager.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := manager.HandleEvent(context.Background(), queryTestEvent("hello")); err != nil {
			t.Fatal(err)
		}
		if captured == nil {
			t.Fatal("handler did not capture Context.Render")
		}
		stopCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := manager.Stop(stopCtx); err != nil {
			t.Fatal(err)
		}
		if _, err := captured.Render(context.Background(), sdk.RenderRequest{HTML: "<p>x</p>"}); !errors.Is(err, sdk.ErrNotRunning) {
			t.Fatalf("render after stop error = %v, want ErrNotRunning", err)
		}
		if outcome := captured.RenderWithFallback(context.Background(), sdk.RenderRequest{HTML: "<p>x</p>"}); !errors.Is(outcome.Err, sdk.ErrNotRunning) {
			t.Fatalf("fallback after stop = %+v, want ErrNotRunning", outcome)
		}
	})
}

// 同一张渲染图的字节在交给插件前必须拷贝：插件改写结果不能污染后端，
// 也不能影响下一次调用。
func TestScopedRendererReturnsIsolatedImageCopies(t *testing.T) {
	backend := &fakeRenderer{image: sdk.RenderImage{Data: []byte("original"), Width: 480, Height: 640, Format: "jpeg"}}
	manager := renderTestManager(t, backend)
	var first, second, format string
	var width, height int
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "render-copy", Version: "1", Capabilities: []sdk.Capability{sdk.CapabilityRender}},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "any", Event: "message"}, func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
				request := sdk.RenderRequest{HTML: "<p>card</p>", Options: sdk.RenderOptions{Width: 480, Height: 640}}
				image1, err := c.Render.Render(ctx, request)
				if err != nil {
					return sdk.Stop, err
				}
				first = string(image1.Data)
				image1.Data[0] = 'X'
				image2, err := c.Render.Render(ctx, request)
				if err != nil {
					return sdk.Stop, err
				}
				second = string(image2.Data)
				width, height = image2.Width, image2.Height
				format = image2.Format
				return sdk.Stop, nil
			})
		},
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)
	if err := manager.HandleEvent(context.Background(), queryTestEvent("hello")); err != nil {
		t.Fatal(err)
	}
	if first != "original" || second != "original" {
		t.Fatalf("image copies = first %q second %q", first, second)
	}
	if width != 480 || height != 640 || format != "jpeg" {
		t.Fatalf("image metadata = %dx%d %q", width, height, format)
	}
	if string(backend.image.Data) != "original" {
		t.Fatalf("backend image was mutated: %q", backend.image.Data)
	}
	requests := backend.snapshot()
	if len(requests) != 2 {
		t.Fatalf("backend requests = %d, want 2", len(requests))
	}
	if requests[0].HTML != "<p>card</p>" || requests[0].Options.Width != 480 || requests[0].Options.Height != 640 {
		t.Fatalf("request was not passed through: %+v", requests[0])
	}
}

// 超过单次发送上限的图片不能进入消息，两条入口都要给出超限错误与可读降级。
func TestScopedRendererRejectsOversizedImages(t *testing.T) {
	oversized := make([]byte, sdk.MaxRenderImageBytes+1)
	backend := &fakeRenderer{image: sdk.RenderImage{Data: oversized, Width: 64, Height: 64}}
	manager := renderTestManager(t, backend)
	var renderErr error
	var fallback sdk.RenderOutcome
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "render-oversized", Version: "1", Capabilities: []sdk.Capability{sdk.CapabilityRender}},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "any", Event: "message"}, func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
				request := sdk.RenderRequest{HTML: "<p>big</p>"}
				_, renderErr = c.Render.Render(ctx, request)
				fallback = c.Render.RenderWithFallback(ctx, request)
				return sdk.Stop, nil
			})
		},
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	startManager(t, manager)
	if err := manager.HandleEvent(context.Background(), queryTestEvent("hello")); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(renderErr, sdk.ErrRenderImageTooLarge) {
		t.Fatalf("error = %v, want ErrRenderImageTooLarge", renderErr)
	}
	if fallback.Image != nil || !errors.Is(fallback.Err, sdk.ErrRenderImageTooLarge) {
		t.Fatalf("fallback = %+v, want image-free oversize outcome", fallback)
	}
	if !strings.Contains(fallback.Text, "8 MiB") {
		t.Fatalf("fallback text = %q, want the send limit named", fallback.Text)
	}
}

// 后端已经给出可读文案时沿用它；后端什么都没给时 SDK 自己合成一条，
// 插件永远拿到可以直接发给用户的文本。
func TestScopedRendererFallbackTextHandling(t *testing.T) {
	t.Run("keeps backend text", func(t *testing.T) {
		backend := &fakeRenderer{text: "图片暂时不可用：渲染超时，请稍后重试。", err: errors.New("render timeout")}
		manager := renderTestManager(t, backend)
		var fallback sdk.RenderOutcome
		plugin := &fakePlugin{
			descriptor: sdk.Descriptor{ID: "render-text", Version: "1", Capabilities: []sdk.Capability{sdk.CapabilityRender}},
			rules: func(router sdk.Router) error {
				return router.Rule(sdk.Rule{ID: "any", Event: "message"}, func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
					fallback = c.Render.RenderWithFallback(ctx, sdk.RenderRequest{HTML: "<p>x</p>"})
					return sdk.Stop, nil
				})
			},
		}
		if err := manager.Register(plugin); err != nil {
			t.Fatal(err)
		}
		startManager(t, manager)
		if err := manager.HandleEvent(context.Background(), queryTestEvent("hello")); err != nil {
			t.Fatal(err)
		}
		if fallback.Image != nil || fallback.Text != "图片暂时不可用：渲染超时，请稍后重试。" {
			t.Fatalf("fallback = %+v, want backend text preserved", fallback)
		}
		if fallback.Err == nil {
			t.Fatal("fallback err = nil, want the classified backend error kept")
		}
	})

	t.Run("synthesizes text for an empty outcome", func(t *testing.T) {
		backend := &fakeRenderer{}
		manager := renderTestManager(t, backend)
		var fallback sdk.RenderOutcome
		plugin := &fakePlugin{
			descriptor: sdk.Descriptor{ID: "render-empty", Version: "1", Capabilities: []sdk.Capability{sdk.CapabilityRender}},
			rules: func(router sdk.Router) error {
				return router.Rule(sdk.Rule{ID: "any", Event: "message"}, func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
					fallback = c.Render.RenderWithFallback(ctx, sdk.RenderRequest{HTML: "<p>x</p>"})
					return sdk.Stop, nil
				})
			},
		}
		if err := manager.Register(plugin); err != nil {
			t.Fatal(err)
		}
		startManager(t, manager)
		if err := manager.HandleEvent(context.Background(), queryTestEvent("hello")); err != nil {
			t.Fatal(err)
		}
		if fallback.Image != nil || strings.TrimSpace(fallback.Text) == "" || fallback.Err == nil {
			t.Fatalf("fallback = %+v, want synthesized text and a contract error", fallback)
		}
	})
}

// TaskContext.Render 与 Context.Render 使用同一门面：任务默认拿到非 nil
// 渲染器，成功后同样返回拷贝。
func TestTaskContextRenderIsScopedAndAvailable(t *testing.T) {
	backend := &fakeRenderer{image: sdk.RenderImage{Data: []byte("task-png"), Width: 320, Height: 200}}
	manager := renderTestManager(t, backend)
	result := make(chan sdk.RenderImage, 1)
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: "task-render", Version: "1", Capabilities: []sdk.Capability{sdk.CapabilityRender}},
		rules: func(router sdk.Router) error {
			return router.Task(sdk.Task{ID: "once"}, func(ctx context.Context, task *sdk.TaskContext) error {
				image, err := task.Render.Render(ctx, sdk.RenderRequest{HTML: "<p>task</p>", Options: sdk.RenderOptions{Width: 320, Height: 200}})
				if err != nil {
					return err
				}
				result <- image
				return nil
			})
		},
	}
	if err := manager.Register(plugin); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := manager.Stop(stopCtx); err != nil {
			t.Errorf("Stop() error = %v", err)
		}
	}()
	select {
	case image := <-result:
		if string(image.Data) != "task-png" || image.Width != 320 || image.Height != 200 {
			t.Fatalf("task render image = %+v", image)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("task did not render")
	}
}
