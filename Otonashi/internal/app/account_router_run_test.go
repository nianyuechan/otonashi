package app

// account_router_run_test.go pins the mixed-access failure contract: a runner
// that exits while the caller's context is still live (for example the reverse
// websocket listener failing to bind while a forward client keeps reconnecting)
// must cancel the sibling runners and surface an error instead of hanging.

import (
	"context"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/nianyuechan/otonashi/Otonashi/internal/adapter/onebotv11"
	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
)

type discardDispatcher struct{}

func (discardDispatcher) Dispatch(context.Context, *event.Event) {}

func discardTestLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestAccountRouterRunPropagatesReverseListenFailure(t *testing.T) {
	endpoint := newFakeAccountEndpoint(t, 10001)
	defer endpoint.close()
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()

	logger := discardTestLogger()
	router := newAccountRouter(logger, 10001)
	client, err := onebotv11.NewClient(onebotv11.Options{
		URL: endpoint.wsURL(), AccessToken: "mixed-token", Handler: discardDispatcher{}, Logger: logger,
		RequestTimeout: time.Second, HeartbeatInterval: time.Minute,
		ReconnectInitial: 5 * time.Millisecond, ReconnectMax: 20 * time.Millisecond,
		ExpectedSelfID: 10001,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := router.addClient(client, 10001, true); err != nil {
		t.Fatal(err)
	}
	reverse, err := onebotv11.NewReverseServer(onebotv11.ReverseOptions{
		Listen: occupied.Addr().String(), Path: config.DefaultReverseWSPath, AccessToken: "mixed-token", Logger: logger,
		Accept: func(context.Context, *websocket.Conn, int64) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	router.setReverse(reverse)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- router.Run(ctx) }()
	select {
	case runErr := <-done:
		if runErr == nil {
			t.Fatal("Run() error = nil, want the reverse listen failure")
		}
		if !strings.Contains(runErr.Error(), "reverse websocket") || !strings.Contains(runErr.Error(), "listen reverse websocket") {
			t.Fatalf("Run() error = %v, want reverse websocket listen failure", runErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("accountRouter.Run hung after the reverse listener failed")
	}
	if client.Stats().Connected {
		t.Fatal("forward client still connected after the shared context was cancelled")
	}
}

func TestAppRunPropagatesReverseListenFailureInsteadOfHanging(t *testing.T) {
	endpoint := newFakeAccountEndpoint(t, 10001)
	defer endpoint.close()
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()

	cfg := config.Default()
	cfg.Storage.Path = filepath.Join(sqliteTempDir(t), "reverse-fail.sqlite")
	cfg.OneBot.URL = endpoint.wsURL()
	cfg.OneBot.AccessToken = "mixed-token"
	cfg.OneBot.RequestTimeout = 2 * time.Second
	cfg.OneBot.Reconnect.Initial = 10 * time.Millisecond
	cfg.OneBot.Reconnect.Max = 50 * time.Millisecond
	cfg.OneBot.ReverseWS = config.ReverseWS{
		Enabled: true, Listen: occupied.Addr().String(), Path: config.DefaultReverseWSPath,
	}
	withOfflineMemes(t, &cfg)
	application, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = application.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan error, 1)
	go func() { finished <- application.Run(ctx) }()
	select {
	case runErr := <-finished:
		if runErr == nil {
			t.Fatal("App.Run() error = nil, want the reverse listener failure")
		}
		if !strings.Contains(runErr.Error(), "reverse websocket") {
			t.Fatalf("App.Run() error = %v, want reverse websocket failure", runErr)
		}
	case <-time.After(10 * time.Second):
		cancel()
		<-finished
		t.Fatal("App.Run hung after the reverse listener failed")
	}
}
