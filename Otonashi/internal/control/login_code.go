package control

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/url"
	"sync"
	"time"
)

const (
	loginCodeTTL   = 3 * time.Minute
	maxLoginCodes  = 16
	loginCodeBytes = 32
)

var errControlClosed = errors.New("control plane is not running")

// loginCodeStore holds short-lived single-use codes in memory only. It never
// persists a code and never logs one; the map is bounded and expired entries
// are swept lazily on issue/consume, so no background goroutine is needed.
type loginCodeStore struct {
	mu      sync.Mutex
	now     func() time.Time
	ttl     time.Duration
	entries map[string]time.Time
}

func newLoginCodeStore(now func() time.Time) *loginCodeStore {
	return &loginCodeStore{now: now, ttl: loginCodeTTL, entries: make(map[string]time.Time)}
}

func (s *loginCodeStore) issue() (string, time.Time, error) {
	raw := make([]byte, loginCodeBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	code := base64.RawURLEncoding.EncodeToString(raw)
	now := s.now()
	expires := now.Add(s.ttl)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepLocked(now)
	if len(s.entries) >= maxLoginCodes {
		var oldestCode string
		var oldest time.Time
		for candidate, until := range s.entries {
			if oldestCode == "" || until.Before(oldest) {
				oldestCode = candidate
				oldest = until
			}
		}
		delete(s.entries, oldestCode)
	}
	s.entries[code] = expires
	return code, expires, nil
}

// consume atomically removes a code. Only the caller that deletes the entry
// succeeds; a concurrent second attempt always observes a miss.
func (s *loginCodeStore) consume(code string) bool {
	if code == "" {
		return false
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepLocked(now)
	expires, ok := s.entries[code]
	if !ok {
		return false
	}
	delete(s.entries, code)
	return expires.After(now)
}

func (s *loginCodeStore) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepLocked(s.now())
	return len(s.entries)
}

func (s *loginCodeStore) sweepLocked(now time.Time) {
	for code, expires := range s.entries {
		if !expires.After(now) {
			delete(s.entries, code)
		}
	}
}

// IssueLoginCode creates a single-use code for the current server instance.
// The returned duration is the remaining lifetime of that code.
func (s *Server) IssueLoginCode() (string, time.Duration, error) {
	if s == nil {
		return "", 0, errControlClosed
	}
	select {
	case <-s.done:
		return "", 0, errControlClosed
	default:
	}
	code, expires, err := s.codes.issue()
	if err != nil {
		return "", 0, err
	}
	return code, expires.Sub(s.now()), nil
}

// LoginURL builds the loopback direct-login URL for a freshly issued code.
// The one-time code lives in the URL fragment so it never reaches an HTTP
// request line or a reverse-proxy access log.
func (s *Server) LoginURL(code string) string {
	if s == nil {
		return ""
	}
	return "http://" + s.addr + "/#code=" + url.QueryEscape(code)
}
