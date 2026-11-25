package deer_test

import (
	"context"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/deer"
)

type reservedCommandPlugin struct {
	id       string
	priority int
	pattern  string
	handled  atomic.Bool
}

func (p *reservedCommandPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{ID: p.id, Version: "1", Priority: p.priority, Events: []string{"message"}}
}

func (p *reservedCommandPlugin) Register(router sdk.Router) error {
	return router.Rule(sdk.Rule{ID: p.id + ".command", Event: "message", Pattern: p.pattern}, func(context.Context, *sdk.Context) (sdk.Result, error) {
		p.handled.Store(true)
		return sdk.Stop, nil
	})
}

func (p *reservedCommandPlugin) Start(context.Context) error { return nil }
func (p *reservedCommandPlugin) Stop(context.Context) error  { return nil }

func TestDeerUsesSDKCommandArbitrationWithoutApplicationInjection(t *testing.T) {
	registry, err := pluginconfig.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	sender := &deerCaptureSender{}
	renderer := &deerFakeRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), pluginmanager.Options{
		Stores: storage.NewMemory(), Render: renderer, Config: registry,
	})

	// A system-like higher-priority slice owns 鹿. Deer must yield through the
	// standard context arbiter even though app.go no longer injects a deer
	// specific callback.
	system := &reservedCommandPlugin{id: "system.reserved", priority: 10, pattern: `^鹿$`}
	if err := manager.Register(system); err != nil {
		t.Fatal(err)
	}
	if err := manager.Register(deer.New(deer.Options{Now: func() time.Time {
		return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local)
	}})); err != nil {
		t.Fatal(err)
	}
	// A later, lower-priority slice must not suppress deer's own command.
	later := &reservedCommandPlugin{id: "logier.customapi.reserved", priority: 5000, pattern: `^看鹿$`}
	if err := manager.Register(later); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := manager.Stop(ctx); err != nil {
			t.Errorf("Stop() error = %v", err)
		}
	})

	if err := manager.HandleEvent(context.Background(), deerPrivateEvent(10, 20, "鹿")); err != nil {
		t.Fatal(err)
	}
	if !system.handled.Load() {
		t.Fatal("higher-priority owner did not handle 鹿")
	}
	if sender.count() != 0 {
		t.Fatalf("deer replied to a reserved literal: %+v", sender.outgoing)
	}
	if len(renderer.requests) != 0 {
		t.Fatalf("deer rendered a reserved literal: %+v", renderer.requests)
	}

	if err := manager.HandleEvent(context.Background(), deerPrivateEvent(10, 20, "看鹿")); err != nil {
		t.Fatal(err)
	}
	if sender.count() != 1 {
		t.Fatalf("deer was suppressed by a later plugin: replies = %d", sender.count())
	}
}
