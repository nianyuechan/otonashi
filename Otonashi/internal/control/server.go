package control

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/observability"
)

const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self'; font-src 'self'; connect-src 'self'; frame-ancestors 'none'; object-src 'none'; base-uri 'self'; form-action 'self'"

// DefaultSessionTTL is used when Options.SessionTTL is zero.
const DefaultSessionTTL = 8 * time.Hour

// sessionCookieName is deliberately specific to this control plane. It is
// HttpOnly and SameSite=Strict and holds a signed v1 session, never the
// configured token itself.
const sessionCookieName = "otonashi_control_session"

// csrfHeader is required on cookie-authenticated unsafe methods. Browsers
// cannot attach custom headers cross-origin without a preflight, and the
// preflight fails because the control plane never answers CORS.
const csrfHeader = "X-Otonashi-Control"

// Server is a running control plane. A nil *Server means the feature is
// disabled: no listener, no goroutine, no session storage.
type Server struct {
	addr string
	port string

	token           string
	ttl             time.Duration
	now             func() time.Time
	logger          Logger
	sessions        *sessionManager
	codes           *loginCodeStore
	limiter         *loginLimiter
	opts            Options
	diagnosticSlots chan struct{}

	httpServer *http.Server
	listener   net.Listener
	done       chan struct{}

	// host serves the read-only host view. It is either the application's
	// shared sampler (Options.Host) or a control-owned fallback; neither starts
	// a goroutine of its own.
	host func() *hostSnapshot

	closeOnce sync.Once
	closeErr  error
}

// Start binds the control plane on a loopback address. The caller must have
// already decided that the feature is enabled; an empty listen address is an
// error here, not a silent disable, so a misconfigured enable cannot look like
// a healthy no-op.
func Start(opts Options) (*Server, error) {
	if strings.TrimSpace(opts.Listen) == "" {
		return nil, errors.New("control listen address is required")
	}
	if strings.TrimSpace(opts.Token) == "" {
		return nil, errors.New("control token is required")
	}
	if opts.Plugins == nil {
		return nil, errors.New("control plugin catalog is required")
	}
	if opts.Settings == nil {
		return nil, errors.New("control settings service is required")
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	logger := opts.Logger
	if logger == nil {
		logger = discardLogger{}
	}
	ttl := opts.SessionTTL
	if ttl <= 0 {
		ttl = DefaultSessionTTL
	}

	listener, err := observability.ListenLoopback(opts.Listen)
	if err != nil {
		return nil, fmt.Errorf("control %w", err)
	}
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("control bound address %s: %w", listener.Addr(), err)
	}

	server := &Server{
		addr:            listener.Addr().String(),
		port:            port,
		token:           opts.Token,
		ttl:             ttl,
		now:             now,
		logger:          logger,
		sessions:        newSessionManager(opts.Token, now, ttl),
		codes:           newLoginCodeStore(now),
		limiter:         &loginLimiter{},
		opts:            opts,
		diagnosticSlots: make(chan struct{}, 32),
		listener:        listener,
		done:            make(chan struct{}),
	}
	// A single synchronous reading seeds the CPU baseline so the first request
	// measures a real interval. It costs well under a millisecond and starts
	// no background timer. The application may inject its own shared sampler;
	// otherwise the control plane owns a private one.
	host := opts.Host
	if host == nil {
		sampler := newHostSampler(now)
		sampler.Prime()
		host = sampler.Snapshot
	}
	server.host = host
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", server.handleIndex)
	mux.HandleFunc("GET /assets/{name}", server.handleAsset)
	mux.HandleFunc("POST /api/auth/login", server.handleLogin)
	mux.HandleFunc("POST /api/auth/logout", server.authenticated(server.handleLogout))
	mux.HandleFunc("GET /api/auth/session", server.handleSessionInfo)
	mux.HandleFunc("GET /api/overview", server.authenticated(server.handleOverview))
	mux.HandleFunc("GET /api/diagnostics", server.authenticated(server.handleDiagnostics))
	mux.HandleFunc("GET /api/host", server.authenticated(server.handleHost))
	mux.HandleFunc("GET /api/background", server.authenticated(server.handleBackground))
	mux.HandleFunc("GET /api/plugins", server.authenticated(server.handlePlugins))
	mux.HandleFunc("POST /api/plugins/{id}/enable", server.authenticated(server.handlePluginEnable))
	mux.HandleFunc("POST /api/plugins/{id}/disable", server.authenticated(server.handlePluginDisable))
	mux.HandleFunc("GET /api/plugins/{id}/config", server.authenticated(server.handlePluginConfigGet))
	mux.HandleFunc("PUT /api/plugins/{id}/config", server.authenticated(server.handlePluginConfigPut))
	mux.HandleFunc("GET /api/system/config", server.authenticated(server.handleSystemConfig))
	mux.HandleFunc("GET /api/system/setup", server.authenticated(server.handleSetupConfigGet))
	mux.HandleFunc("PUT /api/system/setup", server.authenticated(server.handleSetupConfigPut))
	mux.HandleFunc("GET /api/logs", server.authenticated(server.handleLogs))
	mux.HandleFunc("GET /api/help/card", server.authenticated(server.handleHelpCard))

	server.httpServer = &http.Server{
		Handler:           server.securityHeaders(mux),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	go func() {
		defer close(server.done)
		// Serve returns after Shutdown or listener close; ErrServerClosed is the
		// expected path and needs no log line.
		_ = server.httpServer.Serve(listener)
	}()
	logger.Info("control plane listening", "addr", server.addr)
	return server, nil
}

// Addr returns the bound host:port, or "" for a nil server. It is useful when
// the caller requested port 0.
func (s *Server) Addr() string {
	if s == nil {
		return ""
	}
	return s.addr
}

// Close stops accepting requests, lets in-flight handlers finish within a
// bounded budget and waits for the serve goroutine. It is idempotent.
func (s *Server) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := s.httpServer.Shutdown(ctx); err != nil {
			s.closeErr = err
			_ = s.httpServer.Close()
		}
		_ = s.listener.Close()
		select {
		case <-s.done:
		case <-time.After(3 * time.Second):
			if s.closeErr == nil {
				s.closeErr = errors.New("control server did not stop in time")
			}
		}
		s.logger.Info("control plane stopped", "addr", s.addr)
	})
	return s.closeErr
}

// securityHeaders applies the shared browser hardening. Cache-Control defaults
// to no-store for API/auth responses; static handlers override it with a
// revalidating cache policy before writing the response.
func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

type discardLogger struct{}

func (discardLogger) Info(string, ...any)  {}
func (discardLogger) Warn(string, ...any)  {}
func (discardLogger) Error(string, ...any) {}
