package memes

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"testing"
	"time"
)

// TestMemeServerHelperProcess is the child used by the supervisor tests: a real
// HTTP server on a test port, no Python required.
func TestMemeServerHelperProcess(t *testing.T) {
	if os.Getenv("GO_MEME_HELPER") != "1" {
		return
	}
	listener, err := net.Listen("tcp", os.Getenv("GO_MEME_HELPER_ADDR"))
	if err != nil {
		os.Exit(1)
	}
	_ = http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"version":"helper"}`))
	}))
}

func memeHelperCommand(addr string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=TestMemeServerHelperProcess")
	cmd.Env = append(os.Environ(), "GO_MEME_HELPER=1", "GO_MEME_HELPER_ADDR="+addr)
	return cmd
}

func memeFreeAddr(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate probe port: %v", err)
	}
	defer listener.Close()
	return listener.Addr().String()
}

func newTestMemeServer(t *testing.T) *memeProcess {
	t.Helper()
	addr := memeFreeAddr(t)
	return &memeProcess{
		addr:    addr,
		logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
		client:  &http.Client{Timeout: time.Second},
		command: func() *exec.Cmd { return memeHelperCommand(addr) },
	}
}

func waitForHealthy(t *testing.T, server *memeProcess, want bool, timeout time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if server.healthy() == want {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

// TestMemeServerStartAndStop proves launch, health and the stop-time kill.
func TestMemeServerStartAndStop(t *testing.T) {
	server := newTestMemeServer(t)
	ctx := context.Background()
	if err := server.start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	if !server.healthy() {
		t.Fatal("generator is not healthy after start")
	}
	server.stop(ctx)
	if !waitForHealthy(t, server, false, 5*time.Second) {
		t.Fatal("generator is still answering after stop")
	}
}

// TestMemeServerRestartsAfterCrash kills the child and waits for the
// supervisor to bring a fresh process up.
func TestMemeServerRestartsAfterCrash(t *testing.T) {
	server := newTestMemeServer(t)
	ctx := context.Background()
	if err := server.start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	server.kill()
	if !waitForHealthy(t, server, false, 5*time.Second) {
		t.Fatal("child did not die after kill")
	}
	if !waitForHealthy(t, server, true, 30*time.Second) {
		t.Fatal("supervisor did not restart the generator")
	}
	server.stop(ctx)
}

// TestMemeServerStopDoesNotRestart proves the supervisor is fully stopped and
// cannot resurrect the process afterwards.
func TestMemeServerStopDoesNotRestart(t *testing.T) {
	server := newTestMemeServer(t)
	ctx := context.Background()
	if err := server.start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	server.stop(ctx)
	if !waitForHealthy(t, server, false, 5*time.Second) {
		t.Fatal("generator is still answering after stop")
	}
	time.Sleep(2 * memeProcessProbeInterval)
	if server.healthy() {
		t.Fatal("generator was restarted after stop")
	}
}

// TestMemeServerAdoptsExistingService proves an already-running generator is
// watched but never killed on stop.
func TestMemeServerAdoptsExistingService(t *testing.T) {
	addr := memeFreeAddr(t)
	external := memeHelperCommand(addr)
	if err := external.Start(); err != nil {
		t.Fatalf("start external helper: %v", err)
	}
	defer func() { _ = external.Process.Kill() }()

	server := &memeProcess{
		addr:   addr,
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		client: &http.Client{Timeout: time.Second},
		command: func() *exec.Cmd {
			t.Fatal("supervisor must not launch when the service is already up")
			return nil
		},
	}
	ctx := context.Background()
	// The external helper needs a moment to bind; only start supervising once
	// it actually answers, otherwise the supervisor would launch a duplicate.
	if !server.waitHealthy(5 * time.Second) {
		t.Fatal("external helper did not become healthy")
	}
	if err := server.start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	if !server.healthy() {
		t.Fatal("existing generator is not healthy")
	}
	server.stop(ctx)
	if !server.healthy() {
		t.Fatal("stop killed the externally owned generator")
	}
}

// TestMemeServerEnvDisabled proves the embedded supervisor is opt-in.
func TestMemeServerEnvDisabled(t *testing.T) {
	t.Setenv("OTONASHI_MEMES_EMBED_SERVER", "")
	if server := newMemeProcessFromEnv(slog.Default()); server != nil {
		t.Fatal("embedded server should be disabled by default")
	}
}

// TestMemeServerEnvEnabled checks the environment wiring used by production.
func TestMemeServerEnvEnabled(t *testing.T) {
	t.Setenv("OTONASHI_MEMES_EMBED_SERVER", "1")
	t.Setenv("OTONASHI_MEMES_SERVER_SCRIPT", `D:\tools\meme-server\official_server.py`)
	t.Setenv("OTONASHI_MEMES_SERVER_WORKDIR", `D:\tools\meme-generator-src`)
	server := newMemeProcessFromEnv(slog.Default())
	if server == nil {
		t.Fatal("embedded server should be enabled")
	}
	if server.script != `D:\tools\meme-server\official_server.py` || server.workDir != `D:\tools\meme-generator-src` {
		t.Fatalf("env wiring = %q / %q", server.script, server.workDir)
	}
}
