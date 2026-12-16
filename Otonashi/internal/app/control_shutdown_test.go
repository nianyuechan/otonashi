package app

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

type blockingIllustrationProvider struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (p *blockingIllustrationProvider) Illustration(ctx context.Context, _ logier.IllustrationRequest) (logier.Illustration, error) {
	p.once.Do(func() { close(p.started) })
	select {
	case <-p.release:
		return logier.Illustration{}, errors.New("blocking illustration released")
	case <-ctx.Done():
		return logier.Illustration{}, ctx.Err()
	}
}

func startSlowBackgroundRequest(t *testing.T, address, token string, provider *blockingIllustrationProvider) (done chan struct{}, cancel context.CancelFunc) {
	t.Helper()
	requestCtx, cancelRequest := context.WithCancel(context.Background())
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, "http://"+address+"/api/background", nil)
	if err != nil {
		cancelRequest()
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	done = make(chan struct{})
	client := &http.Client{Timeout: 15 * time.Second}
	go func() {
		defer close(done)
		response, err := client.Do(request)
		if err == nil {
			_, _ = io.Copy(io.Discard, response.Body)
			_ = response.Body.Close()
		}
	}()
	select {
	case <-provider.started:
	case <-time.After(3 * time.Second):
		cancelRequest()
		t.Fatal("slow control background request did not reach the provider")
	}
	return done, cancelRequest
}

func TestControlPlaneCloseErrorPropagatesToClose(t *testing.T) {
	cfg := controlTestConfig(t)
	application, err := NewWith(cfg, Options{DisableBuiltinDebug: true})
	if err != nil {
		t.Fatal(err)
	}
	provider := &blockingIllustrationProvider{started: make(chan struct{}), release: make(chan struct{})}
	application.illustration = provider
	if err := application.startControlServer(); err != nil {
		t.Fatalf("start control: %v", err)
	}
	address := application.ControlAddr()
	if address == "" {
		t.Fatal("control server did not bind")
	}
	done, cancelRequest := startSlowBackgroundRequest(t, address, cfg.Control.Token, provider)
	defer cancelRequest()

	closeErr := application.Close()
	close(provider.release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("slow control request did not finish after Close")
	}
	if closeErr == nil || !strings.Contains(closeErr.Error(), "stop control plane") {
		t.Fatalf("Close error = %v, want propagated stop control plane error", closeErr)
	}
}

func TestControlPlaneCloseErrorPropagatesToRun(t *testing.T) {
	cfg := statsE2EConfig(t)
	cfg.Control = config.Control{
		Enabled: true, Listen: "127.0.0.1:0", Token: "control-shutdown-secret", SessionTTL: time.Minute,
	}
	fake := newYenaiFakeOneBot(t, cfg.OneBot.AccessToken)
	cfg.OneBot.URL = fake.wsURL()
	application, err := NewWith(cfg, Options{})
	if err != nil {
		t.Fatal(err)
	}
	provider := &blockingIllustrationProvider{started: make(chan struct{}), release: make(chan struct{})}
	application.illustration = provider

	runCtx, cancelRun := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- application.Run(runCtx) }()

	deadline := time.Now().Add(10 * time.Second)
	var address string
	for time.Now().Before(deadline) {
		address = application.ControlAddr()
		if address != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if address == "" {
		cancelRun()
		t.Fatal("control server did not start with Run")
	}
	done, cancelRequest := startSlowBackgroundRequest(t, address, cfg.Control.Token, provider)
	defer cancelRequest()
	cancelRun()

	var runErr error
	select {
	case runErr = <-runDone:
	case <-time.After(15 * time.Second):
		t.Fatal("Run did not return after cancellation")
	}
	close(provider.release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("slow control request did not finish after Run")
	}
	if runErr == nil || !strings.Contains(runErr.Error(), "stop control plane") {
		t.Fatalf("Run error = %v, want propagated stop control plane error", runErr)
	}
	if err := application.Close(); err != nil {
		t.Fatalf("Close after Run: %v", err)
	}
}

func TestLateControlStartAfterCloseLeavesNoListener(t *testing.T) {
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := probe.Addr().String()
	_ = probe.Close()

	cfg := controlTestConfig(t)
	cfg.Control.Listen = address
	application, err := NewWith(cfg, Options{DisableBuiltinDebug: true})
	if err != nil {
		t.Fatal(err)
	}
	bound := make(chan struct{})
	resume := make(chan struct{})
	application.controlStartHook = func() {
		close(bound)
		<-resume
	}
	startDone := make(chan error, 1)
	go func() { startDone <- application.startControlServer() }()
	select {
	case <-bound:
	case <-time.After(3 * time.Second):
		t.Fatal("control.Start did not reach the start hook")
	}

	if err := application.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	close(resume)
	select {
	case startErr := <-startDone:
		if !errors.Is(startErr, errControlPlaneClosed) {
			t.Fatalf("late start error = %v, want errControlPlaneClosed", startErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("late startControlServer did not return")
	}
	if application.ControlAddr() != "" {
		t.Fatal("late control start published a server after Close")
	}
	client := &http.Client{Timeout: 300 * time.Millisecond}
	if response, err := client.Get("http://" + address + "/"); err == nil {
		_ = response.Body.Close()
		t.Fatal("late control listener is still reachable after Close")
	}
	rebind, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatalf("late control listener kept the port open: %v", err)
	}
	_ = rebind.Close()
}

type restartableBlockingPlugin struct {
	entered     chan struct{}
	release     chan struct{}
	enteredOnce sync.Once
	starts      atomic.Int32
	stops       atomic.Int32
}

func (p *restartableBlockingPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{ID: "test.restartable", Version: "1"}
}

func (p *restartableBlockingPlugin) Register(sdk.Router) error { return nil }

func (p *restartableBlockingPlugin) Start(context.Context) error {
	p.starts.Add(1)
	return nil
}

func (p *restartableBlockingPlugin) Stop(context.Context) error {
	p.stops.Add(1)
	p.enteredOnce.Do(func() { close(p.entered) })
	<-p.release
	return nil
}

func TestUnloadTimedOutPluginReloadsAndClosesCleanly(t *testing.T) {
	cfg := statusTestConfig(t, "http://127.0.0.1:1")
	plugin := &restartableBlockingPlugin{entered: make(chan struct{}), release: make(chan struct{})}
	application, err := NewWith(cfg, Options{DisableBuiltinPlugins: true, ExtraPlugins: []sdk.Plugin{plugin}})
	if err != nil {
		t.Fatal(err)
	}
	if err := application.plugins.Start(context.Background()); err != nil {
		t.Fatalf("start manager: %v", err)
	}
	if !application.plugins.PluginRunning("test.restartable") {
		t.Fatal("restartable plugin is not running after manager start")
	}

	unloadCtx, unloadCancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	unloadErr := application.plugins.Unload(unloadCtx, "test.restartable")
	unloadCancel()
	if !errors.Is(unloadErr, context.DeadlineExceeded) {
		t.Fatalf("Unload error = %v, want context.DeadlineExceeded", unloadErr)
	}
	select {
	case <-plugin.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("plugin Stop hook was not entered")
	}
	close(plugin.release)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := application.plugins.PluginInfoByID("test.restartable"); !ok {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, ok := application.plugins.PluginInfoByID("test.restartable"); ok {
		t.Fatal("timed-out plugin was not removed after Stop returned")
	}
	if err := application.plugins.Load(context.Background(), plugin); err != nil {
		t.Fatalf("reload after timed-out unload: %v", err)
	}
	if !application.plugins.PluginRunning("test.restartable") {
		t.Fatal("reloaded plugin is not running")
	}
	if plugin.starts.Load() != 2 {
		t.Fatalf("Start calls = %d, want 2", plugin.starts.Load())
	}
	if err := application.Close(); err != nil {
		t.Fatalf("Close after reload: %v", err)
	}
	if application.plugins.PluginRunning("test.restartable") {
		t.Fatal("plugin still running after Close")
	}
}
