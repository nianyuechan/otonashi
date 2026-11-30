package memes

// server.go supervises the local meme-generator Python process so the bot can
// own its whole lifecycle: launch on plugin start, probe health, restart after a
// crash with capped backoff, and kill the process tree on plugin stop. The
// supervisor is disabled unless OTONASHI_MEMES_EMBED_SERVER is set, so a
// deployment that runs the generator elsewhere pays nothing.

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	memeProcessProbePath     = "/meme/version"
	memeProcessProbeInterval = 3 * time.Second
	memeProcessStartTimeout  = 25 * time.Second
	memeProcessMaxBackoff    = 30 * time.Second
)

// memeProcess owns one Python generator process.
type memeProcess struct {
	python  string
	script  string
	workDir string
	addr    string
	logger  *slog.Logger
	client  *http.Client
	// command is a test seam; production uses the Python command below.
	command func() *exec.Cmd

	mu    sync.Mutex
	cmd   *exec.Cmd
	owned bool

	stopCh chan struct{}
	doneCh chan struct{}
}

// newMemeProcessFromEnv builds the supervisor from operator environment
// variables. It returns nil when the embedded server is not requested.
func newMemeProcessFromEnv(logger *slog.Logger) *memeProcess {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("OTONASHI_MEMES_EMBED_SERVER"))) {
	case "1", "true", "yes", "on":
	default:
		return nil
	}
	server := &memeProcess{
		python:  memeProcessEnv("OTONASHI_MEMES_PYTHON", "python"),
		script:  memeProcessEnv("OTONASHI_MEMES_SERVER_SCRIPT", `tools\meme-server\official_server.py`),
		workDir: memeProcessEnv("OTONASHI_MEMES_SERVER_WORKDIR", `tools\meme-generator-src`),
		addr:    memeProcessEnv("OTONASHI_MEMES_SERVER_ADDR", "127.0.0.1:8000"),
		logger:  logger,
		client:  &http.Client{Timeout: 2 * time.Second},
	}
	return server
}

func memeProcessEnv(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

// healthy reports whether the generator answers its version endpoint.
func (s *memeProcess) healthy() bool {
	response, err := s.client.Get("http://" + s.addr + memeProcessProbePath)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	return response.StatusCode == http.StatusOK
}

// launch starts the Python process and reaps it asynchronously.
func (s *memeProcess) launch() error {
	var cmd *exec.Cmd
	if s.command != nil {
		cmd = s.command()
	} else {
		cmd = exec.Command(s.python, s.script)
		cmd.Dir = s.workDir
		cmd.Env = append(os.Environ(), "PYTHONPATH="+s.workDir)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("memes: start generator: %w", err)
	}
	s.mu.Lock()
	s.cmd = cmd
	s.owned = true
	s.mu.Unlock()
	go func() { _ = cmd.Wait() }()
	return nil
}

// waitHealthy polls until the process answers or the timeout elapses.
func (s *memeProcess) waitHealthy(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if s.healthy() {
			return true
		}
		time.Sleep(400 * time.Millisecond)
	}
	return false
}

// start launches the generator when needed and starts the supervisor loop. If
// an external generator already answers, it is only watched, never adopted.
func (s *memeProcess) start(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.stopCh = make(chan struct{})
	s.doneCh = make(chan struct{})
	if s.healthy() {
		s.logger.Info("meme generator already running, watching only", "addr", s.addr)
		go s.watch(ctx)
		return nil
	}
	if err := s.launch(); err != nil {
		return err
	}
	if !s.waitHealthy(memeProcessStartTimeout) {
		s.kill()
		return fmt.Errorf("memes: generator did not become healthy on %s", s.addr)
	}
	s.logger.Info("meme generator started", "addr", s.addr)
	go s.watch(ctx)
	return nil
}

// watch probes the generator and restarts it after failures with capped
// backoff. It always reaps the process on return.
func (s *memeProcess) watch(ctx context.Context) {
	defer close(s.doneCh)
	backoff := time.Second
	for {
		select {
		case <-ctx.Done():
			s.kill()
			return
		case <-s.stopCh:
			s.kill()
			return
		case <-time.After(memeProcessProbeInterval):
		}
		if s.healthy() {
			backoff = time.Second
			continue
		}
		s.logger.Warn("meme generator unhealthy, restarting", "addr", s.addr, "backoff", backoff)
		s.kill()
		if err := s.launch(); err != nil {
			s.logger.Error("meme generator restart failed", "error", err)
		} else if s.waitHealthy(memeProcessStartTimeout) {
			backoff = time.Second
			continue
		}
		select {
		case <-ctx.Done():
			s.kill()
			return
		case <-s.stopCh:
			s.kill()
			return
		case <-time.After(backoff):
		}
		if backoff < memeProcessMaxBackoff {
			backoff *= 2
			if backoff > memeProcessMaxBackoff {
				backoff = memeProcessMaxBackoff
			}
		}
	}
}

// stop terminates the supervisor and the process tree.
func (s *memeProcess) stop(ctx context.Context) {
	if s == nil || s.stopCh == nil {
		return
	}
	close(s.stopCh)
	select {
	case <-s.doneCh:
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
	}
	s.kill()
}

// kill terminates the whole process tree on Windows and falls back to
// Process.Kill elsewhere. It is safe to call repeatedly.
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
		_ = exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F").Run()
		return
	}
	_ = cmd.Process.Kill()
}
