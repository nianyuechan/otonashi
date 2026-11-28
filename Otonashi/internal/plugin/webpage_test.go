package plugin

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type fakeWebpage struct {
	result sdk.WebpageResult
	err    error
	calls  int
}

func (f *fakeWebpage) Inspect(context.Context, sdk.WebpageRequest) (sdk.WebpageResult, error) {
	f.calls++
	if f.err != nil {
		return sdk.WebpageResult{}, f.err
	}
	return f.result, nil
}

func webpageTestManager(t *testing.T, backend sdk.WebpageInspector) *Manager {
	t.Helper()
	return NewWithOptions(&fakeSender{}, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{Webpage: backend})
}

func TestScopedWebpageEnforcesCapabilityAndBackend(t *testing.T) {
	t.Run("missing capability", func(t *testing.T) {
		manager := webpageTestManager(t, &fakeWebpage{})
		var inspectErr error
		plugin := &fakePlugin{
			descriptor: sdk.Descriptor{ID: "no-webpage-capability", Version: "1"},
			rules: func(router sdk.Router) error {
				return router.Rule(sdk.Rule{ID: "any", Event: "message"}, func(_ context.Context, c *sdk.Context) (sdk.Result, error) {
					_, inspectErr = c.Webpage.Inspect(context.Background(), sdk.WebpageRequest{URL: "https://example.com/"})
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
		if !errors.Is(inspectErr, sdk.ErrCapabilityRequired) || !strings.Contains(inspectErr.Error(), string(sdk.CapabilityWebpage)) {
			t.Fatalf("error = %v, want capability-required with webpage capability", inspectErr)
		}
	})

	t.Run("no backend", func(t *testing.T) {
		manager := webpageTestManager(t, nil)
		var inspectErr error
		plugin := &fakePlugin{
			descriptor: sdk.Descriptor{ID: "no-webpage-backend", Version: "1", Capabilities: []sdk.Capability{sdk.CapabilityWebpage}},
			rules: func(router sdk.Router) error {
				return router.Rule(sdk.Rule{ID: "any", Event: "message"}, func(_ context.Context, c *sdk.Context) (sdk.Result, error) {
					_, inspectErr = c.Webpage.Inspect(context.Background(), sdk.WebpageRequest{URL: "https://example.com/"})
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
		if !errors.Is(inspectErr, sdk.ErrWebpageUnavailable) {
			t.Fatalf("error = %v, want ErrWebpageUnavailable", inspectErr)
		}
	})
}

func TestScopedWebpageCopiesResultAndRejectsOversizedScreenshot(t *testing.T) {
	backend := &fakeWebpage{result: sdk.WebpageResult{
		URL: "https://example.com/", FinalURL: "https://example.com/final", Title: "title",
		Redirects: []string{"https://example.com/"}, Screenshot: []byte("png"),
	}}
	manager := webpageTestManager(t, backend)
	var got sdk.WebpageResult
	var inspectErr error
	const pluginID = "webpage-copy"
	plugin := &fakePlugin{
		descriptor: sdk.Descriptor{ID: pluginID, Version: "1", Capabilities: []sdk.Capability{sdk.CapabilityWebpage}},
		rules: func(router sdk.Router) error {
			return router.Rule(sdk.Rule{ID: "any", Event: "message"}, func(_ context.Context, c *sdk.Context) (sdk.Result, error) {
				got, inspectErr = c.Webpage.Inspect(context.Background(), sdk.WebpageRequest{URL: "https://example.com/"})
				if inspectErr == nil {
					got.Screenshot[0] = 'X'
					got.Redirects[0] = "mutated"
				}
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
	if inspectErr != nil {
		t.Fatalf("Inspect error = %v", inspectErr)
	}
	if backend.calls != 1 || string(backend.result.Screenshot) != "png" || backend.result.Redirects[0] != "https://example.com/" {
		t.Fatalf("plugin mutation leaked into backend: %+v calls=%d", backend.result, backend.calls)
	}

	backend.result.Screenshot = make([]byte, sdk.MaxRenderImageBytes+1)
	got, inspectErr = sdk.WebpageResult{}, nil
	if err := manager.HandleEvent(context.Background(), queryTestEvent("hello")); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(inspectErr, sdk.ErrWebpageTooLarge) {
		t.Fatalf("oversized screenshot error = %v", inspectErr)
	}
	if len(got.Screenshot) != 0 {
		t.Fatalf("oversized screenshot leaked through: %d bytes", len(got.Screenshot))
	}
}
