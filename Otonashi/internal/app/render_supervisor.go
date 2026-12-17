package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	renderReadyProbeTimeout = 800 * time.Millisecond
	renderSupervisorStopTTL = 5 * time.Second
)

// renderProcess is the minimal managed-child surface; unit tests use a stub.
type renderProcess interface {
	PID() int
	Done() <-chan struct{}
	SignalTerminate() error
	Kill() error
}

type execRenderProcess struct {
	cmd  *exec.Cmd
	done chan struct{}
}

func (p *execRenderProcess) PID() int {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

func (p *execRenderProcess) Done() <-chan struct{} { return p.done }

func (p *execRenderProcess) SignalTerminate() error {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	err := p.cmd.Process.Signal(syscall.SIGTERM)
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}

func (p *execRenderProcess) Kill() error {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	err := p.cmd.Process.Kill()
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}

func startManagedRenderProcess(executable string, args []string, dir string) (renderProcess, error) {
	cmd := exec.Command(executable, args...)
	cmd.Dir = dir
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &execRenderProcess{cmd: cmd, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(p.done)
	}()
	return p, nil
}

// renderTarget is the parsed loopback destination of cfg.Render.URL.
type renderTarget struct {
	address  string // host:port passed to go-render -addr
	readyURL string // http://host:port/readyz
}

// parseLoopbackRenderTarget accepts only http(s) URLs whose hostname resolves
// literally to loopback (127.0.0.0/8, ::1 or localhost).
func parseLoopbackRenderTarget(raw string) (renderTarget, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return renderTarget{}, false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return renderTarget{}, false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return renderTarget{}, false
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return renderTarget{}, false
	}
	if host != "localhost" {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return renderTarget{}, false
		}
	}
	port := parsed.Port()
	if port == "" {
		if scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	address := net.JoinHostPort(host, port)
	return renderTarget{
		address:  address,
		readyURL: scheme + "://" + address + "/readyz",
	}, true
}

func defaultRenderReadyProbe(ctx context.Context, readyURL string, timeout time.Duration) bool {
	if timeout <= 0 {
		timeout = renderReadyProbeTimeout
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(probeCtx, http.MethodGet, readyURL, nil)
	if err != nil {
		return false
	}
	client := &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, Timeout: timeout}
	response, err := client.Do(request)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	return response.StatusCode == http.StatusOK
}

func renderExecutableName() string {
	if runtime.GOOS == "windows" {
		return "go-render.exe"
	}
	return "go-render"
}

func findSiblingRenderExecutable(dir string) (string, bool) {
	if strings.TrimSpace(dir) == "" {
		return "", false
	}
	candidate := filepath.Join(dir, renderExecutableName())
	info, err := os.Stat(candidate)
	if err != nil || info.IsDir() {
		return "", false
	}
	return candidate, true
}

func defaultRunCommand(name string, args ...string) error {
	return exec.Command(name, args...).Run()
}

// renderSupervisor launches a sibling go-render executable for a loopback
// render.url when /readyz is not already served by an external instance. It
// never blocks callers (Start only spawns a bounded background probe) and
// Close terminates only the child process it started.
type renderSupervisor struct {
	renderURL     string
	executableDir string
	logger        *slog.Logger
	probeTimeout  time.Duration
	stopTimeout   time.Duration

	goos        string
	runCommand  func(name string, args ...string) error
	findExe     func() (string, bool)
	probeReady  func(ctx context.Context, readyURL string, timeout time.Duration) bool
	startRender func(executable string, args []string, dir string) (renderProcess, error)

	mu         sync.Mutex
	started    bool
	closed     bool
	cancel     context.CancelFunc
	done       chan struct{}
	process    renderProcess
	owned      bool
	reused     bool
	launches   int
	probeCalls int
}

func newRenderSupervisor(renderURL string, logger *slog.Logger) *renderSupervisor {
	dir := ""
	if executable, err := os.Executable(); err == nil {
		dir = filepath.Dir(executable)
	}
	s := &renderSupervisor{
		renderURL:     renderURL,
		executableDir: dir,
		logger:        logger,
		probeTimeout:  renderReadyProbeTimeout,
		stopTimeout:   renderSupervisorStopTTL,
		goos:          runtime.GOOS,
		runCommand:    defaultRunCommand,
	}
	s.findExe = func() (string, bool) { return findSiblingRenderExecutable(s.executableDir) }
	s.probeReady = defaultRenderReadyProbe
	s.startRender = startManagedRenderProcess
	return s
}

// Start performs the probe and optional launch asynchronously so it never
// delays the control plane or the rest of the application startup.
func (s *renderSupervisor) Start(parent context.Context) {
	if s == nil {
		return
	}
	if parent == nil {
		parent = context.Background()
	}
	s.mu.Lock()
	if s.started || s.closed {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parent)
	s.started = true
	s.cancel = cancel
	s.done = make(chan struct{})
	done := s.done
	s.mu.Unlock()
	go func() {
		defer close(done)
		defer cancel()
		s.ensure(ctx)
	}()
}

// ensure probes and, when needed and possible, launches go-render. It is safe
// to call directly in tests without Start.
func (s *renderSupervisor) ensure(ctx context.Context) {
	if s == nil || ctx == nil {
		return
	}
	if ctx.Err() != nil {
		return
	}
	target, ok := parseLoopbackRenderTarget(s.renderURL)
	if !ok {
		return
	}
	executable, ok := s.findExe()
	if !ok || strings.TrimSpace(executable) == "" {
		return
	}
	s.mu.Lock()
	s.probeCalls++
	s.mu.Unlock()
	if s.probeReady(ctx, target.readyURL, s.probeTimeout) {
		s.mu.Lock()
		s.reused = true
		s.mu.Unlock()
		return
	}
	if ctx.Err() != nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	process, err := s.startRender(executable, []string{"-addr", target.address}, filepath.Dir(executable))
	if err != nil {
		s.mu.Unlock()
		s.warn("render supervisor failed to start go-render", "error", err)
		return
	}
	s.process = process
	s.owned = true
	s.launches++
	s.mu.Unlock()
	s.info("render supervisor started go-render", "path", executable, "addr", target.address, "pid", process.PID())
}

func (s *renderSupervisor) warn(msg string, args ...any) {
	if s != nil && s.logger != nil {
		s.logger.Warn(msg, args...)
	}
}

func (s *renderSupervisor) info(msg string, args ...any) {
	if s != nil && s.logger != nil {
		s.logger.Info(msg, args...)
	}
}

// Close cancels any in-flight probe and terminates only a process this
// supervisor launched. An external instance that answered /readyz is left
// untouched.
func (s *renderSupervisor) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	s.closed = true
	cancel := s.cancel
	done := s.done
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(renderSupervisorStopTTL):
		}
	}
	s.mu.Lock()
	process := s.process
	owned := s.owned
	s.process = nil
	s.owned = false
	s.mu.Unlock()
	if !owned || process == nil {
		return nil
	}
	return s.terminate(process)
}

func (s *renderSupervisor) terminate(process renderProcess) error {
	if process == nil {
		return nil
	}
	select {
	case <-process.Done():
		return nil
	default:
	}
	goos := s.goos
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos == "windows" {
		run := s.runCommand
		if run == nil {
			run = defaultRunCommand
		}
		if err := run("taskkill", "/PID", strconv.Itoa(process.PID()), "/T", "/F"); err != nil {
			select {
			case <-process.Done():
				return nil
			default:
				return fmt.Errorf("render supervisor taskkill: %w", err)
			}
		}
		return nil
	}
	if err := process.SignalTerminate(); err != nil {
		select {
		case <-process.Done():
			return nil
		default:
			return fmt.Errorf("render supervisor terminate: %w", err)
		}
	}
	timeout := s.stopTimeout
	if timeout <= 0 {
		timeout = renderSupervisorStopTTL
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-process.Done():
		return nil
	case <-timer.C:
	}
	if err := process.Kill(); err != nil {
		select {
		case <-process.Done():
			return nil
		default:
			return fmt.Errorf("render supervisor kill: %w", err)
		}
	}
	select {
	case <-process.Done():
	case <-time.After(timeout):
	}
	return nil
}
