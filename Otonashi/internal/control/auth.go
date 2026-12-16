package control

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	loginFailureLimit  = 5
	loginFailureWindow = time.Minute
	maxLoginBodyBytes  = 4 << 10

	sessionVersionPrefix = "v1."
	sessionKeyDomain     = "otonashi-control-session-v1:"
	maxSessionTokenBytes = 4096
	maxRevokedSessions   = 1024
)

type authMethod string

const (
	authMethodToken   authMethod = "token"
	authMethodSession authMethod = "session"
)

type authState struct {
	method     authMethod
	expires    time.Time
	jti        string
	fromCookie bool
}

// authenticated wraps a handler with the control-plane authentication and CSRF
// boundary. It is never applied to /healthz or /status: those belong to the
// read-only observability server.
func (s *Server) authenticated(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		state, ok := s.authenticate(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
			return
		}
		if state.fromCookie && isUnsafeMethod(r.Method) && !s.cookieRequestAllowed(r) {
			writeError(w, http.StatusForbidden, "csrf_rejected", "request origin or control header rejected")
			return
		}
		next(w, r)
	}
}

func (s *Server) authenticate(r *http.Request) (authState, bool) {
	if header := r.Header.Get("Authorization"); header != "" {
		token, ok := bearerToken(header)
		if !ok {
			return authState{}, false
		}
		if secureEqual(token, s.token) {
			return authState{method: authMethodToken}, true
		}
		if claims, ok := s.sessions.verify(token); ok {
			return authState{method: authMethodSession, expires: claims.expires, jti: claims.JTI}, true
		}
		return authState{}, false
	}
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || cookie.Value == "" {
		return authState{}, false
	}
	claims, ok := s.sessions.verify(cookie.Value)
	if !ok {
		return authState{}, false
	}
	return authState{method: authMethodSession, expires: claims.expires, jti: claims.JTI, fromCookie: true}, true
}

func bearerToken(header string) (string, bool) {
	const prefix = "Bearer "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return "", false
	}
	token := strings.TrimSpace(header[len(prefix):])
	if token == "" {
		return "", false
	}
	return token, true
}

func secureEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func isUnsafeMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

// cookieRequestAllowed implements the double check for ambient credentials:
// a custom header (not settable by cross-origin forms) and, when the browser
// sends one, a loopback same-port Origin. Bearer requests skip this because the
// credential is not attached automatically by the browser.
func (s *Server) cookieRequestAllowed(r *http.Request) bool {
	if r.Header.Get(csrfHeader) != "1" {
		return false
	}
	if site := r.Header.Get("Sec-Fetch-Site"); strings.EqualFold(site, "cross-site") {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	if origin == "null" {
		return false
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Scheme != "http" || parsed.Host == "" {
		return false
	}
	if parsed.Port() != s.port {
		return false
	}
	return isLoopbackHost(parsed.Hostname())
}

// loginOriginAllowed rejects a cross-site login attempt when the browser sends
// an Origin or Sec-Fetch-Site: cross-site. A login CSRF has little value here
// (the attacker cannot supply the token), but rejecting it keeps the whole
// surface consistent.
func (s *Server) loginOriginAllowed(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); strings.EqualFold(site, "cross-site") {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" || origin == "null" {
		return origin == ""
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Scheme != "http" || parsed.Host == "" {
		return false
	}
	return parsed.Port() == s.port && isLoopbackHost(parsed.Hostname())
}

func isLoopbackHost(host string) bool {
	switch host {
	case "localhost":
		return true
	case "::1":
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

type loginRequest struct {
	Token string `json:"token"`
	Code  string `json:"code"`
}

type loginResponse struct {
	Authenticated bool   `json:"authenticated"`
	ExpiresAt     string `json:"expires_at"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !s.loginOriginAllowed(r) {
		writeError(w, http.StatusForbidden, "origin_rejected", "login origin rejected")
		return
	}
	now := s.now()
	if allowed, retryAfter := s.limiter.allow(now); !allowed {
		if retryAfter < 1 {
			retryAfter = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many failed login attempts")
		return
	}
	var request loginRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxLoginBodyBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "request body must be {\"token\":\"...\"} or {\"code\":\"...\"}")
		return
	}
	hasToken := strings.TrimSpace(request.Token) != ""
	hasCode := strings.TrimSpace(request.Code) != ""
	if hasToken == hasCode {
		writeError(w, http.StatusBadRequest, "invalid_request", "request body must contain exactly one of token or code")
		return
	}
	if hasToken {
		if !secureEqual(request.Token, s.token) {
			s.limiter.recordFailure(now)
			s.logger.Warn("control login rejected", "remote", remoteHost(r), "method", "token")
			writeError(w, http.StatusUnauthorized, "invalid_token", "invalid control token")
			return
		}
	} else if !s.codes.consume(request.Code) {
		s.limiter.recordFailure(now)
		s.logger.Warn("control login rejected", "remote", remoteHost(r), "method", "code")
		writeError(w, http.StatusUnauthorized, "invalid_code", "invalid or expired login code")
		return
	}
	s.limiter.reset()
	session, expires, err := s.sessions.create()
	if err != nil {
		s.logger.Error("control session creation failed", "error", err)
		writeError(w, http.StatusInternalServerError, "session_error", "could not create a session")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    session,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(s.ttl / time.Second),
	})
	writeJSON(w, http.StatusOK, loginResponse{
		Authenticated: true,
		ExpiresAt:     expires.UTC().Format(time.RFC3339Nano),
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	state, _ := s.authenticate(r)
	if state.method == authMethodSession && state.jti != "" {
		s.sessions.revoke(state.jti, state.expires)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": false})
}

type sessionResponse struct {
	Authenticated bool   `json:"authenticated"`
	Method        string `json:"method,omitempty"`
	ExpiresAt     string `json:"expires_at,omitempty"`
}

// handleSessionInfo answers 200 with authenticated=false for an anonymous
// probe. It never returns 401: the UI needs this endpoint to decide between the
// login form and the dashboard.
func (s *Server) handleSessionInfo(w http.ResponseWriter, r *http.Request) {
	state, ok := s.authenticate(r)
	if !ok {
		writeJSON(w, http.StatusOK, sessionResponse{Authenticated: false})
		return
	}
	response := sessionResponse{Authenticated: true, Method: string(state.method)}
	if !state.expires.IsZero() {
		response.ExpiresAt = state.expires.UTC().Format(time.RFC3339Nano)
	}
	writeJSON(w, http.StatusOK, response)
}

func remoteHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return "unknown"
	}
	return host
}

// sessionClaims is the signed portion of a control session. exp is an absolute
// Unix timestamp; jti makes logout revocable without a server-side session map.
type sessionClaims struct {
	JTI string `json:"jti"`
	Exp int64  `json:"exp"`

	expires time.Time
}

// sessionManager signs self-contained v1 sessions with a key derived from the
// configured control token. Restarting the process keeps cookies valid as long
// as the token is unchanged; rotating the token invalidates every old cookie.
// Revoked jtis are kept only in memory, bounded, and swept lazily.
type sessionManager struct {
	mu        sync.Mutex
	key       []byte
	ttl       time.Duration
	now       func() time.Time
	revoked   map[string]time.Time
	lastSweep time.Time
}

func newSessionManager(token string, now func() time.Time, ttl time.Duration) *sessionManager {
	sum := sha256.Sum256([]byte(sessionKeyDomain + token))
	return &sessionManager{
		key:     sum[:],
		ttl:     ttl,
		now:     now,
		revoked: make(map[string]time.Time),
	}
}

func (m *sessionManager) create() (string, time.Time, error) {
	rawJTI := make([]byte, 24)
	if _, err := rand.Read(rawJTI); err != nil {
		return "", time.Time{}, err
	}
	expires := m.now().Add(m.ttl)
	payload, err := json.Marshal(sessionClaims{
		JTI: base64.RawURLEncoding.EncodeToString(rawJTI),
		Exp: expires.Unix(),
	})
	if err != nil {
		return "", time.Time{}, err
	}
	return m.sign(payload), expires, nil
}

func (m *sessionManager) sign(payload []byte) string {
	encodedPayload := base64.RawURLEncoding.EncodeToString(payload)
	signingInput := sessionVersionPrefix + encodedPayload
	mac := hmac.New(sha256.New, m.key)
	_, _ = mac.Write([]byte(signingInput))
	signature := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return signingInput + "." + signature
}

func (m *sessionManager) verify(token string) (sessionClaims, bool) {
	if len(token) == 0 || len(token) > maxSessionTokenBytes {
		return sessionClaims{}, false
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] != "v1" || parts[1] == "" || parts[2] == "" {
		return sessionClaims{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(payload) == 0 {
		return sessionClaims{}, false
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(signature) != sha256.Size {
		return sessionClaims{}, false
	}
	mac := hmac.New(sha256.New, m.key)
	_, _ = mac.Write([]byte(parts[0] + "." + parts[1]))
	if !hmac.Equal(signature, mac.Sum(nil)) {
		return sessionClaims{}, false
	}
	var claims sessionClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return sessionClaims{}, false
	}
	if claims.JTI == "" || len(claims.JTI) > 128 || claims.Exp <= 0 {
		return sessionClaims{}, false
	}
	now := m.now()
	expires := time.Unix(claims.Exp, 0)
	if !expires.After(now) {
		return sessionClaims{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepRevokedLocked(now)
	if revokedUntil, ok := m.revoked[claims.JTI]; ok && revokedUntil.After(now) {
		return sessionClaims{}, false
	}
	claims.expires = expires
	return claims, true
}

func (m *sessionManager) revoke(jti string, expires time.Time) {
	if jti == "" || !expires.After(m.now()) {
		return
	}
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepRevokedLocked(now)
	m.revoked[jti] = expires
	if len(m.revoked) > maxRevokedSessions {
		var oldestJTI string
		var oldest time.Time
		for candidate, until := range m.revoked {
			if oldestJTI == "" || until.Before(oldest) {
				oldestJTI = candidate
				oldest = until
			}
		}
		delete(m.revoked, oldestJTI)
	}
}

func (m *sessionManager) revokedCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepRevokedLocked(m.now())
	return len(m.revoked)
}

func (m *sessionManager) sweepRevokedLocked(now time.Time) {
	if now.Sub(m.lastSweep) < time.Minute && len(m.revoked) > 0 {
		return
	}
	for jti, expires := range m.revoked {
		if !expires.After(now) {
			delete(m.revoked, jti)
		}
	}
	m.lastSweep = now
}

// loginLimiter bounds failed token/code guesses per process. The control plane
// is loopback-only and single-operator, so a per-IP table would add state
// without changing the threat model; the fixed window keeps memory constant.
type loginLimiter struct {
	mu          sync.Mutex
	failures    int
	windowStart time.Time
}

func (l *loginLimiter) allow(now time.Time) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.prepareLocked(now)
	if l.failures < loginFailureLimit {
		return true, 0
	}
	remaining := l.windowStart.Add(loginFailureWindow).Sub(now)
	seconds := int((remaining + time.Second - 1) / time.Second)
	if seconds < 1 {
		seconds = 1
	}
	return false, seconds
}

func (l *loginLimiter) recordFailure(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.prepareLocked(now)
	l.failures++
}

func (l *loginLimiter) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.failures = 0
	l.windowStart = time.Time{}
}

func (l *loginLimiter) prepareLocked(now time.Time) {
	if l.windowStart.IsZero() || now.Sub(l.windowStart) >= loginFailureWindow {
		l.windowStart = now
		l.failures = 0
	}
}
