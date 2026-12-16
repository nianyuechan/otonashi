package memes

// server.go supervises the local meme-generator Python process so the bot can
// own its whole lifecycle: launch on plugin start, probe health, restart after a
// crash with capped backoff, and kill the process tree on plugin stop. The
// supervisor is disabled unless OTONASHI_MEMES_EMBED_SERVER is set, so a
// deployment that runs the generator elsewhere pays nothing.

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	memeProcessProbePath     = "/meme/version"
	memeProcessProbeInterval = 3 * time.Second
	// memeProcessProbeTimeout bounds one health probe. A heavy GIF render holds
	// the generator's GIL for seconds, so the probe must be patient enough to
	// tell "busy" from "dead"; a 2s budget killed healthy processes.
	memeProcessProbeTimeout = 5 * time.Second
	memeProcessStartTimeout = 25 * time.Second
	memeProcessMaxBackoff   = 30 * time.Second
	memeProcessKillTimeout  = 5 * time.Second
	// memeProcessUnhealthyRuns is how many consecutive failed probes precede a
	// restart. A single slow answer is not evidence of a crash.
	memeProcessUnhealthyRuns = 3
	memeProcessMaxLogBytes   = 1 << 20
	memeProcessLogTailBytes  = 2048
)

// memeProcess owns one Python generator process.
type memeProcess struct {
	python  string
	script  string
	workDir string
	addr    string
	logger  *slog.Logger
	client  *http.Client
	// logPath captures the child's stdout/stderr; empty disables the capture.
	logPath string
	// probeInterval is a test seam; zero uses memeProcessProbeInterval.
	probeInterval time.Duration
	// startTimeout is a test seam for the restart health wait; zero uses
	// memeProcessStartTimeout.
	startTimeout time.Duration
	// command is a test seam; production uses the Python command below.
	command func() *exec.Cmd

	lifecycleMu sync.Mutex
	mu          sync.Mutex
	cmd         *exec.Cmd
	owned       bool
	watch       *memeWatch
}

// memeWatch is one supervisor generation. A timed-out stop leaves its watch
// isolated; a later start must wait for it to exit before installing another.
type memeWatch struct {
	ctx      context.Context
	cancel   context.CancelFunc
	stopCh   chan struct{}
	doneCh   chan struct{}
	stopOnce sync.Once
}

func newMemeWatch(parent context.Context) *memeWatch {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	return &memeWatch{ctx: ctx, cancel: cancel, stopCh: make(chan struct{}), doneCh: make(chan struct{})}
}

func (w *memeWatch) stop() {
	if w == nil {
		return
	}
	w.stopOnce.Do(func() {
		close(w.stopCh)
		w.cancel()
	})
}

// newMemeProcessFromEnv builds the supervisor from operator environment
// variables. It returns nil when the embedded server is not requested.
func newMemeProcessFromEnv(logger *slog.Logger) *memeProcess {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("OTONASHI_MEMES_EMBED_SERVER"))) {
	case "1", "true", "yes", "on":
	default:
		return nil
	}
	if logger == nil {
		logger = slog.Default()
	}
	server := &memeProcess{
		python:  memeProcessEnv("OTONASHI_MEMES_PYTHON", "python"),
		script:  memeProcessEnv("OTONASHI_MEMES_SERVER_SCRIPT", `tools\meme-server\official_server.py`),
		workDir: memeProcessEnv("OTONASHI_MEMES_SERVER_WORKDIR", `tools\meme-generator-src`),
		addr:    memeProcessEnv("OTONASHI_MEMES_SERVER_ADDR", "127.0.0.1:8000"),
		logPath: memeProcessEnv("OTONASHI_MEMES_SERVER_LOG", filepath.Join("logs", "meme-generator.log")),
		logger:  logger,
		client: &http.Client{
			Timeout: memeProcessProbeTimeout,
			// The generator is a loopback child process. A system HTTP proxy would
			// only add latency or break the probe outright.
			Transport: &http.Transport{Proxy: nil},
		},
	}
	return server
}

func memeProcessEnv(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

// probe asks the generator for its version.
func (s *memeProcess) probe() error {
	return s.probeContext(context.Background())
}

// probeContext asks the generator for its version and aborts as soon as the
// supplied context is cancelled, so a plugin Stop cannot wait out the full
// probe timeout.
func (s *memeProcess) probeContext(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+s.addr+memeProcessProbePath, nil)
	if err != nil {
		return err
	}
	response, err := s.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("probe status %d", response.StatusCode)
	}
	return nil
}

// healthy reports whether the generator answers its version endpoint.
func (s *memeProcess) healthy() bool {
	return s.healthyContext(context.Background())
}

func (s *memeProcess) healthyContext(ctx context.Context) bool {
	return s.probeContext(ctx) == nil
}

// resolve returns absolute, verified script and work directory paths. Windows
// resolves a relative executable path against the parent's current directory
// (cmd.Dir only sets the child's working directory), so a relative default
// silently misses the file when the bot is not started from the repo root.
func (s *memeProcess) resolve() (string, string, error) {
	script, err := filepath.Abs(s.script)
	if err != nil {
		return "", "", fmt.Errorf("memes: resolve generator script %q: %w", s.script, err)
	}
	if info, err := os.Stat(script); err != nil || info.IsDir() {
		return "", "", fmt.Errorf("memes: generator script not found: %s", script)
	}
	workDir, err := filepath.Abs(s.workDir)
	if err != nil {
		return "", "", fmt.Errorf("memes: resolve generator workdir %q: %w", s.workDir, err)
	}
	if info, err := os.Stat(workDir); err != nil || !info.IsDir() {
		return "", "", fmt.Errorf("memes: generator workdir not found: %s", workDir)
	}
	return script, workDir, nil
}

// openLog opens the capture file shared by every generation of the child.
func (s *memeProcess) openLog() *os.File {
	if s.logPath == "" {
		return nil
	}
	path, err := filepath.Abs(s.logPath)
	if err != nil {
		s.logger.Warn("meme generator log path invalid", "path", s.logPath, "error", err)
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.logger.Warn("meme generator log directory unavailable", "path", path, "error", err)
		return nil
	}
	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if info, err := os.Stat(path); err == nil && info.Size() > memeProcessMaxLogBytes {
		flags = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	}
	file, err := os.OpenFile(path, flags, 0o644)
	if err != nil {
		s.logger.Warn("meme generator log open failed", "path", path, "error", err)
		return nil
	}
	return file
}

// tailLog returns the last chunk of captured output so a crash reason reaches
// the main log even when nobody is watching the generator log file.
func (s *memeProcess) tailLog() string {
	if s.logPath == "" {
		return ""
	}
	path, err := filepath.Abs(s.logPath)
	if err != nil {
		return ""
	}
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() == 0 {
		return ""
	}
	offset := info.Size() - memeProcessLogTailBytes
	if offset < 0 {
		offset = 0
	}
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(file, memeProcessLogTailBytes))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// launch starts the Python process and reaps it asynchronously.
func (s *memeProcess) launch() error {
	var (
		cmd     *exec.Cmd
		logFile *os.File
	)
	if s.command != nil {
		cmd = s.command()
	} else {
		script, workDir, err := s.resolve()
		if err != nil {
			return err
		}
		cmd = exec.Command(s.python, script)
		cmd.Dir = workDir
		cmd.Env = append(os.Environ(), "PYTHONPATH="+workDir, "PYTHONUNBUFFERED=1")
		logFile = s.openLog()
		if logFile != nil {
			cmd.Stdout = logFile
			cmd.Stderr = logFile
		}
		s.logger.Info("meme generator launching",
			"python", s.python, "script", script, "workdir", workDir, "addr", s.addr)
	}
	if err := cmd.Start(); err != nil {
		if logFile != nil {
			_ = logFile.Close()
		}
		return fmt.Errorf("memes: start generator: %w", err)
	}
	s.mu.Lock()
	s.cmd = cmd
	s.owned = true
	s.mu.Unlock()
	go s.reap(cmd, logFile)
	return nil
}

// reap waits for the child, closes its log and reports an unexpected exit with
// the captured output, so a Python import error or traceback is never silent.
func (s *memeProcess) reap(cmd *exec.Cmd, logFile *os.File) {
	err := cmd.Wait()
	if logFile != nil {
		_ = logFile.Close()
	}
	s.mu.Lock()
	deliberate := s.cmd != cmd
	if s.cmd == cmd {
		s.cmd = nil
	}
	s.mu.Unlock()
	if deliberate {
		return
	}
	exitCode := -1
	if cmd.ProcessState != nil {
		exitCode = cmd.ProcessState.ExitCode()
	}
	attrs := []any{"pid", cmd.Process.Pid, "exit_code", exitCode}
	if err != nil {
		attrs = append(attrs, "error", err)
	}
	if output := s.tailLog(); output != "" {
		attrs = append(attrs, "output", output)
	}
	if exitCode == 0 {
		s.logger.Warn("meme generator exited", attrs...)
		return
	}
	s.logger.Error("meme generator exited", attrs...)
}

// interval returns the probe cadence, honouring the test override.
func (s *memeProcess) interval() time.Duration {
	if s.probeInterval > 0 {
		return s.probeInterval
	}
	return memeProcessProbeInterval
}

// restartStartTimeout returns the health wait bound for a restart, honouring
// the test override.
func (s *memeProcess) restartStartTimeout() time.Duration {
	if s.startTimeout > 0 {
		return s.startTimeout
	}
	return memeProcessStartTimeout
}

// waitHealthy polls until the process answers or the timeout elapses.
func (s *memeProcess) waitHealthy(timeout time.Duration) bool {
	return s.waitHealthyContext(context.Background(), timeout)
}

// waitHealthyContext polls until the process answers, the timeout elapses or
// the context is cancelled. Both the in-flight probe and the 400ms pause stop
// immediately on cancellation.
func (s *memeProcess) waitHealthyContext(ctx context.Context, timeout time.Duration) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var lastErr error
	for {
		if err := waitCtx.Err(); err != nil {
			if lastErr == nil {
				lastErr = err
			}
			s.logger.Warn("meme generator did not become healthy",
				"addr", s.addr, "timeout", timeout, "error", lastErr, "output", s.tailLog())
			return false
		}
		if err := s.probeContext(waitCtx); err == nil {
			return true
		} else {
			lastErr = err
		}
		pause := time.NewTimer(400 * time.Millisecond)
		select {
		case <-waitCtx.Done():
			pause.Stop()
			s.logger.Warn("meme generator did not become healthy",
				"addr", s.addr, "timeout", timeout, "error", lastErr, "output", s.tailLog())
			return false
		case <-pause.C:
		}
	}
}

func (s *memeProcess) currentWatch() *memeWatch {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.watch
}

func (s *memeProcess) beginWatch(parent context.Context) *memeWatch {
	watch := newMemeWatch(parent)
	s.mu.Lock()
	s.watch = watch
	s.mu.Unlock()
	return watch
}

// start launches the generator when needed and starts the supervisor loop. If
// an external generator already answers, it is only watched, never adopted.
// A previous watch left behind by a timed-out stop is cancelled and awaited
// first, so two supervisors never run concurrently.
func (s *memeProcess) start(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if prev := s.currentWatch(); prev != nil {
		prev.stop()
		select {
		case <-prev.doneCh:
			s.mu.Lock()
			if s.watch == prev {
				s.watch = nil
			}
			s.mu.Unlock()
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	healthy := s.healthyContext(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	if healthy {
		s.logger.Info("meme generator already running, watching only", "addr", s.addr)
	} else {
		if err := s.launch(); err != nil {
			return err
		}
		if !s.waitHealthyContext(ctx, memeProcessStartTimeout) {
			s.kill()
			if err := ctx.Err(); err != nil {
				return err
			}
			return fmt.Errorf("memes: generator did not become healthy on %s", s.addr)
		}
		s.logger.Info("meme generator started", "addr", s.addr)
	}
	watch := s.beginWatch(ctx)
	go s.watchLoop(watch)
	return nil
}

// watchLoop probes the generator and restarts it after consecutive failures
// with capped backoff. Every wait and probe uses this generation's context so
// stop cancels them immediately; it always reaps the process on return.
func (s *memeProcess) watchLoop(w *memeWatch) {
	defer close(w.doneCh)
	defer w.cancel()
	backoff := time.Second
	failures := 0
	for {
		timer := time.NewTimer(s.interval())
		select {
		case <-w.ctx.Done():
			timer.Stop()
			s.kill()
			return
		case <-w.stopCh:
			timer.Stop()
			s.kill()
			return
		case <-timer.C:
		}
		err := s.probeContext(w.ctx)
		if w.ctx.Err() != nil {
			s.kill()
			return
		}
		if err == nil {
			backoff = time.Second
			failures = 0
			continue
		}
		failures++
		if failures < memeProcessUnhealthyRuns {
			s.logger.Warn("meme generator probe failed",
				"addr", s.addr, "failures", failures, "threshold", memeProcessUnhealthyRuns, "error", err)
			continue
		}
		s.logger.Warn("meme generator unhealthy, restarting",
			"addr", s.addr, "backoff", backoff, "failures", failures, "error", err, "output", s.tailLog())
		s.kill()
		if launchErr := s.launch(); launchErr != nil {
			s.logger.Error("meme generator restart failed", "error", launchErr)
		} else if s.waitHealthyContext(w.ctx, s.restartStartTimeout()) {
			backoff = time.Second
			failures = 0
			continue
		} else {
			// The restarted process never answered its health probe: reap it
			// now instead of leaving a wedged child alive during the backoff.
			s.kill()
		}
		if w.ctx.Err() != nil {
			s.kill()
			return
		}
		backoffTimer := time.NewTimer(backoff)
		select {
		case <-w.ctx.Done():
			backoffTimer.Stop()
			s.kill()
			return
		case <-w.stopCh:
			backoffTimer.Stop()
			s.kill()
			return
		case <-backoffTimer.C:
		}
		if backoff < memeProcessMaxBackoff {
			backoff *= 2
			if backoff > memeProcessMaxBackoff {
				backoff = memeProcessMaxBackoff
			}
		}
	}
}

// stop terminates the current supervisor generation and the process tree. It
// reports ctx.Err() or a timeout error when the watch could not be joined.
func (s *memeProcess) stop(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	watch := s.currentWatch()
	if watch == nil {
		s.kill()
		return nil
	}
	watch.stop()
	timer := time.NewTimer(memeProcessKillTimeout)
	defer timer.Stop()
	var stopErr error
	select {
	case <-watch.doneCh:
	case <-ctx.Done():
		stopErr = ctx.Err()
	case <-timer.C:
		stopErr = fmt.Errorf("memes supervisor stop timed out")
	}
	s.kill()
	if stopErr == nil {
		s.mu.Lock()
		if s.watch == watch {
			s.watch = nil
		}
		s.mu.Unlock()
	}
	return stopErr
}

// kill terminates the whole process tree on Windows and falls back to
// Process.Kill elsewhere. It is safe to call repeatedly and never blocks the
// supervisor forever on a stuck taskkill.
func (s *memeProcess) kill() {
	s.mu.Lock()
	cmd := s.cmd
	s.cmd = nil
	s.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if runtime.GOOS == "windows" {
		ctx, cancel := context.WithTimeout(context.Background(), memeProcessKillTimeout)
		defer cancel()
		output, err := exec.CommandContext(ctx, "taskkill", "/PID", strconv.Itoa(pid), "/T", "/F").CombinedOutput()
		if err != nil {
			s.logger.Warn("meme generator taskkill failed",
				"pid", pid, "error", err, "output", strings.TrimSpace(string(output)))
		}
		return
	}
	if err := cmd.Process.Kill(); err != nil {
		s.logger.Warn("meme generator kill failed", "pid", pid, "error", err)
	}
}
