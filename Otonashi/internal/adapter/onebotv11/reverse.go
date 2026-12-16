package onebotv11

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// MaxReverseConnections bounds concurrently accepted reverse sockets. OneBot
// deployments normally have a handful of accounts; the cap prevents an
// unauthenticated or misbehaving peer from exhausting file descriptors.
const MaxReverseConnections = 32

// ReverseOptions configures the OneBot v11 reverse websocket server.
type ReverseOptions struct {
	Listen      string
	Path        string
	AccessToken string
	Logger      *slog.Logger
	// Accept runs the accepted socket. It must block until the connection ends
	// or ctx is cancelled; the server waits for it during shutdown. The selfID
	// comes from the required X-Self-ID handshake header.
	Accept func(ctx context.Context, conn *websocket.Conn, selfID int64) error
}

// ReverseServer accepts protocol-side initiated OneBot v11 websocket
// connections. Each accepted socket becomes one Client owned by the caller's
// Accept callback, so forward and reverse accounts share the same action path,
// request timeout, event decoding, and routing table.
type ReverseServer struct {
	opts ReverseOptions
	log  *slog.Logger

	mu       sync.Mutex
	cond     *sync.Cond
	listener net.Listener
	conns    map[*websocket.Conn]struct{}
	closed   bool
}

func NewReverseServer(opts ReverseOptions) (*ReverseServer, error) {
	if strings.TrimSpace(opts.Listen) == "" {
		return nil, fmt.Errorf("reverse websocket listen address is required")
	}
	if strings.TrimSpace(opts.Path) == "" {
		return nil, fmt.Errorf("reverse websocket path is required")
	}
	if !strings.HasPrefix(opts.Path, "/") {
		return nil, fmt.Errorf("reverse websocket path must start with /")
	}
	if strings.TrimSpace(opts.AccessToken) == "" {
		return nil, fmt.Errorf("reverse websocket access token is required")
	}
	if opts.Accept == nil {
		return nil, fmt.Errorf("reverse websocket accept callback is required")
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	s := &ReverseServer{
		opts: opts, log: opts.Logger, conns: make(map[*websocket.Conn]struct{}),
	}
	s.cond = sync.NewCond(&s.mu)
	return s, nil
}

// Addr returns the bound listen address after Run has started, or an empty
// string before that. It is primarily used by tests and startup logs.
func (s *ReverseServer) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener == nil {
		return ""
	}
	return s.listener.Addr().String()
}

// Run listens until ctx is cancelled or the HTTP server exits unexpectedly.
// Shutdown closes the listener and every accepted websocket before waiting for
// the Accept callbacks, so App.Run's intake stage cannot leave a reverse client
// running into plugin shutdown.
func (s *ReverseServer) Run(ctx context.Context) error {
	listener, err := net.Listen("tcp", s.opts.Listen)
	if err != nil {
		return fmt.Errorf("listen reverse websocket: %w", err)
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = listener.Close()
		return nil
	}
	s.listener = listener
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.listener = nil
		s.mu.Unlock()
	}()

	server := &http.Server{
		Handler:           s,
		ReadHeaderTimeout: 10 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	serveErr := make(chan error, 1)
	go func() {
		err := server.Serve(listener)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		serveErr <- err
	}()
	s.log.Info("OneBot reverse websocket listening", "addr", listener.Addr().String(), "path", s.opts.Path)

	select {
	case <-ctx.Done():
		_ = server.Close()
		s.closeConnections()
		s.mu.Lock()
		for len(s.conns) > 0 {
			s.cond.Wait()
		}
		s.mu.Unlock()
		return nil
	case err := <-serveErr:
		s.closeConnections()
		s.mu.Lock()
		for len(s.conns) > 0 {
			s.cond.Wait()
		}
		s.mu.Unlock()
		return err
	}
}

func (s *ReverseServer) closeConnections() {
	s.mu.Lock()
	s.closed = true
	conns := make([]*websocket.Conn, 0, len(s.conns))
	for conn := range s.conns {
		conns = append(conns, conn)
	}
	s.mu.Unlock()
	for _, conn := range conns {
		conn.CloseNow()
	}
}

func (s *ReverseServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != s.opts.Path {
		http.NotFound(w, r)
		return
	}
	if !validBearer(r.Header.Get("Authorization"), s.opts.AccessToken) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	selfID, err := strconv.ParseInt(strings.TrimSpace(r.Header.Get("X-Self-ID")), 10, 64)
	if err != nil || selfID <= 0 {
		http.Error(w, "X-Self-ID header is required", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	if len(s.conns) >= MaxReverseConnections {
		s.mu.Unlock()
		http.Error(w, "too many reverse connections", http.StatusServiceUnavailable)
		return
	}
	s.mu.Unlock()

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		s.log.Warn("OneBot reverse handshake failed", "self_id", selfID, "error", err)
		return
	}
	s.mu.Lock()
	// Re-check under the same lock that inserts the connection: several
	// handshakes can pass the pre-Accept check above while the websocket
	// upgrade is in flight, so only this second check can hold the cap.
	if s.closed || len(s.conns) >= MaxReverseConnections {
		s.mu.Unlock()
		conn.CloseNow()
		return
	}
	s.conns[conn] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.conns, conn)
		s.cond.Broadcast()
		s.mu.Unlock()
		conn.CloseNow()
	}()

	if err := s.opts.Accept(r.Context(), conn, selfID); err != nil && r.Context().Err() == nil {
		s.log.Warn("OneBot reverse connection ended", "self_id", selfID, "error", err)
	}
}

func validBearer(header, token string) bool {
	const prefix = "Bearer "
	if len(header) < len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return false
	}
	got := strings.TrimSpace(header[len(prefix):])
	return subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}
