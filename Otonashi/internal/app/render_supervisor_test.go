package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type stubRenderProcess struct {
	pid           int
	done          chan struct{}
	finishOnce    sync.Once
	mu            sync.Mutex
	signalCalls   int
	killCalls     int
	exitOnSignal  bool
	signalErr     error
	killErr       error
	onSignalExtra func()
}

func newStubRenderProcess(pid int) *stubRenderProcess {
	return &stubRenderProcess{pid: pid, done: make(chan struct{})}
}

func (p *stubRenderProcess) PID() int              { return p.pid }
func (p *stubRenderProcess) Done() <-chan struct{} { return p.done }
func (p *stubRenderProcess) finish()               { p.finishOnce.Do(func() { close(p.done) }) }
func (p *stubRenderProcess) signalCount() int      { p.mu.Lock(); defer p.mu.Unlock(); return p.signalCalls }
func (p *stubRenderProcess) killCount() int        { p.mu.Lock(); defer p.mu.Unlock(); return p.killCalls }
func (p *stubRenderProcess) SignalTerminate() error {
	p.mu.Lock()
	p.signalCalls++
	exit := p.exitOnSignal
	err := p.signalErr
	extra := p.onSignalExtra
	p.mu.Unlock()
	if extra != nil {
		extra()
	}
	if exit {
		p.finish()
	}
	return err
}
func (p *stubRenderProcess) Kill() error {
	p.mu.Lock()
	p.killCalls++
	err := p.killErr
	p.mu.Unlock()
	if err == nil {
		p.finish()
	}
	return err
}

func newStubRenderSupervisor(t *testing.T, renderURL string) *renderSupervisor {
	t.Helper()
	s := &renderSupervisor{
		renderURL:     renderURL,
		executableDir: t.TempDir(),
		probeTimeout:  50 * time.Millisecond,
		stopTimeout:   50 * time.Millisecond,
		goos:          "linux",
		runCommand: func(string, ...string) error {
			return nil
		},
	}
	s.findExe = func() (string, bool) { return filepath.Join(s.executableDir, renderExecutableName()), true }
	s.probeReady = func(context.Context, string, time.Duration) bool { return false }
	s.startRender = func(string, []string, string) (renderProcess, error) {
		return nil, errors.New("unexpected start")
	}
	return s
}

func TestParseLoopbackRenderTarget(t *testing.T) {
	cases := []struct {
		raw      string
		ok       bool
		address  string
		readyURL string
	}{
		{"http://127.0.0.1:18080", true, "127.0.0.1:18080", "http://127.0.0.1:18080/readyz"},
		{"http://localhost:8080/base", true, "localhost:8080", "http://localhost:8080/readyz"},
		{"http://[::1]:9090", true, "[::1]:9090", "http://[::1]:9090/readyz"},
		{"https://127.0.0.1:8443", false, "", ""},
		{"https://127.0.0.1", false, "", ""},
		{"", false, "", ""},
		{"http://example.com:8080", false, "", ""},
		{"http://10.0.0.1:8080", false, "", ""},
		{"ftp://127.0.0.1:21", false, "", ""},
		{"http://user@127.0.0.1:8080", false, "", ""},
		{"not a url", false, "", ""},
	}
	for _, tc := range cases {
		target, ok := parseLoopbackRenderTarget(tc.raw)
		if ok != tc.ok || target.address != tc.address || target.readyURL != tc.readyURL {
			t.Fatalf("parseLoopbackRenderTarget(%q) = %+v,%v; want %s %s ok=%v", tc.raw, target, ok, tc.address, tc.readyURL, tc.ok)
		}
	}
}

func TestRenderSupervisorSkipsNonLoopback(t *testing.T) {
	s := newStubRenderSupervisor(t, "http://example.com:8080")
	calls := 0
	s.findExe = func() (string, bool) { calls++; return "/bin/go-render", true }
	s.probeReady = func(context.Context, string, time.Duration) bool { calls++; return false }
	s.ensure(context.Background())
	if calls != 0 {
		t.Fatalf("non-loopback render URL touched supervisor seams %d times", calls)
	}
}

func TestRenderSupervisorSkipsHTTPSRenderURL(t *testing.T) {
	s := newStubRenderSupervisor(t, "https://127.0.0.1:8443")
	calls := 0
	s.findExe = func() (string, bool) {
		calls++
		return filepath.Join(s.executableDir, "go-render.exe"), true
	}
	s.probeReady = func(context.Context, string, time.Duration) bool { calls++; return false }
	s.startRender = func(string, []string, string) (renderProcess, error) {
		calls++
		return newStubRenderProcess(999), nil
	}
	s.ensure(context.Background())
	if calls != 0 {
		t.Fatalf("https loopback render URL touched supervisor seams %d times, want 0", calls)
	}
}

func TestRenderSupervisorReusesExternalReadyInstance(t *testing.T) {
	s := newStubRenderSupervisor(t, "http://127.0.0.1:18080")
	probes := 0
	readyURL := ""
	s.probeReady = func(_ context.Context, url string, _ time.Duration) bool {
		probes++
		readyURL = url
		return true
	}
	started := 0
	s.startRender = func(string, []string, string) (renderProcess, error) {
		started++
		return newStubRenderProcess(999), nil
	}
	s.ensure(context.Background())
	if probes != 1 || readyURL != "http://127.0.0.1:18080/readyz" {
		t.Fatalf("probe calls=%d url=%q", probes, readyURL)
	}
	if started != 0 {
		t.Fatalf("ready external instance was launched %d times", started)
	}
	if !s.reused || s.launches != 0 {
		t.Fatalf("reused=%v launches=%d, want reused external instance", s.reused, s.launches)
	}
	taskkills := 0
	s.goos = "windows"
	s.runCommand = func(string, ...string) error { taskkills++; return nil }
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if taskkills != 0 {
		t.Fatal("Close killed an external render instance")
	}
}

func TestRenderSupervisorSkipsWhenExecutableMissing(t *testing.T) {
	s := newStubRenderSupervisor(t, "http://127.0.0.1:18080")
	s.findExe = func() (string, bool) { return "", false }
	probes, starts := 0, 0
	s.probeReady = func(context.Context, string, time.Duration) bool { probes++; return false }
	s.startRender = func(string, []string, string) (renderProcess, error) { starts++; return newStubRenderProcess(1), nil }
	s.ensure(context.Background())
	if probes != 0 || starts != 0 {
		t.Fatalf("missing executable probes=%d starts=%d, want 0/0", probes, starts)
	}
}

func TestRenderSupervisorLaunchesAndCleansUpOnWindows(t *testing.T) {
	s := newStubRenderSupervisor(t, "http://127.0.0.1:18080")
	s.goos = "windows"
	s.executableDir = `C:\portable`
	expectedExe := filepath.Join(s.executableDir, "go-render.exe")
	s.findExe = func() (string, bool) { return expectedExe, true }
	var startExe, startDir string
	var startArgs []string
	process := newStubRenderProcess(4321)
	s.startRender = func(exe string, args []string, dir string) (renderProcess, error) {
		startExe, startArgs, startDir = exe, append([]string(nil), args...), dir
		return process, nil
	}
	s.ensure(context.Background())
	if startExe != expectedExe || startDir != s.executableDir {
		t.Fatalf("start = %q dir %q", startExe, startDir)
	}
	if len(startArgs) != 2 || startArgs[0] != "-addr" || startArgs[1] != "127.0.0.1:18080" {
		t.Fatalf("start args = %v, want [-addr 127.0.0.1:18080]", startArgs)
	}
	if !s.owned || s.launches != 1 {
		t.Fatalf("owned=%v launches=%d", s.owned, s.launches)
	}
	var command string
	var commandArgs []string
	s.runCommand = func(name string, args ...string) error {
		command, commandArgs = name, append([]string(nil), args...)
		return nil
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if command != "taskkill" || strings.Join(commandArgs, " ") != "/PID 4321 /T /F" {
		t.Fatalf("cleanup command = %q %v, want taskkill /PID 4321 /T /F", command, commandArgs)
	}
	if s.owned || s.process != nil {
		t.Fatal("supervisor still owns a process after Close")
	}
}

func TestRenderSupervisorUnixSignalsAndKillsOnTimeout(t *testing.T) {
	t.Run("sigterm exits cleanly", func(t *testing.T) {
		s := newStubRenderSupervisor(t, "http://127.0.0.1:18080")
		process := newStubRenderProcess(111)
		process.exitOnSignal = true
		s.startRender = func(string, []string, string) (renderProcess, error) { return process, nil }
		s.ensure(context.Background())
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if process.signalCount() != 1 || process.killCount() != 0 {
			t.Fatalf("signals=%d kills=%d, want 1/0", process.signalCount(), process.killCount())
		}
	})
	t.Run("sigkill after timeout", func(t *testing.T) {
		s := newStubRenderSupervisor(t, "http://127.0.0.1:18080")
		s.stopTimeout = 15 * time.Millisecond
		process := newStubRenderProcess(222)
		s.startRender = func(string, []string, string) (renderProcess, error) { return process, nil }
		s.ensure(context.Background())
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if process.signalCount() != 1 || process.killCount() != 1 {
			t.Fatalf("signals=%d kills=%d, want 1/1", process.signalCount(), process.killCount())
		}
	})
	t.Run("already exited process is left alone", func(t *testing.T) {
		s := newStubRenderSupervisor(t, "http://127.0.0.1:18080")
		process := newStubRenderProcess(333)
		process.finish()
		s.startRender = func(string, []string, string) (renderProcess, error) { return process, nil }
		s.ensure(context.Background())
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if process.signalCount() != 0 || process.killCount() != 0 {
			t.Fatalf("exited process received signals=%d kills=%d", process.signalCount(), process.killCount())
		}
	})
}

func TestRenderSupervisorStartIsNonBlocking(t *testing.T) {
	s := newStubRenderSupervisor(t, "http://127.0.0.1:18080")
	probeStarted := make(chan struct{})
	probeReturned := make(chan struct{})
	s.probeReady = func(ctx context.Context, _ string, _ time.Duration) bool {
		close(probeStarted)
		<-ctx.Done()
		close(probeReturned)
		return false
	}
	returned := make(chan struct{})
	go func() {
		s.Start(context.Background())
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("Start blocked")
	}
	select {
	case <-probeStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("probe never started")
	}
	closed := make(chan struct{})
	go func() {
		_ = s.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not cancel the in-flight probe")
	}
	select {
	case <-probeReturned:
	case <-time.After(2 * time.Second):
		t.Fatal("probe was not unblocked by Close")
	}
}

func TestRenderReadyProbe(t *testing.T) {
	ready := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer ready.Close()
	if !defaultRenderReadyProbe(context.Background(), ready.URL+"/readyz", time.Second) {
		t.Fatal("200 /readyz was not treated as ready")
	}
	starting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer starting.Close()
	if defaultRenderReadyProbe(context.Background(), starting.URL+"/readyz", time.Second) {
		t.Fatal("503 /readyz was treated as ready")
	}
	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := dead.URL
	dead.Close()
	if defaultRenderReadyProbe(context.Background(), deadURL+"/readyz", 100*time.Millisecond) {
		t.Fatal("unreachable /readyz was treated as ready")
	}
}

func TestFindSiblingRenderExecutable(t *testing.T) {
	dir := t.TempDir()
	if _, ok := findSiblingRenderExecutable(dir); ok {
		t.Fatal("empty directory reported a render executable")
	}
	if _, ok := findSiblingRenderExecutable(""); ok {
		t.Fatal("empty dir path reported a render executable")
	}
	path := filepath.Join(dir, renderExecutableName())
	if err := os.WriteFile(path, []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}
	found, ok := findSiblingRenderExecutable(dir)
	if !ok || found != path {
		t.Fatalf("findSiblingRenderExecutable = %q,%v, want %q,true", found, ok, path)
	}
}

func TestAppCloseStopsOwnedRenderSupervisor(t *testing.T) {
	s := newStubRenderSupervisor(t, "http://127.0.0.1:18080")
	s.goos = "windows"
	process := newStubRenderProcess(555)
	s.startRender = func(string, []string, string) (renderProcess, error) { return process, nil }
	s.ensure(context.Background())
	var command string
	s.runCommand = func(name string, args ...string) error {
		command = name + " " + strings.Join(args, " ")
		return nil
	}
	application := &App{renderSupervisor: s}
	if err := application.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if command != "taskkill /PID 555 /T /F" {
		t.Fatalf("App.Close render cleanup = %q", command)
	}
}
