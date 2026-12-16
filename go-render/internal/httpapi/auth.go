package httpapi

import (
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/nianyuechan/otonashi/go-render/pkg/render/api"
)

const bearerPrefix = "Bearer "

// authorized reports whether the Authorization header carries the configured
// bearer token. An empty configured token disables authentication. The token
// comparison itself is constant-time; the prefix check only decides whether the
// comparison runs at all.
func authorized(header, token string) bool {
	if token == "" {
		return true
	}
	// RFC 6750 / RFC 9110: the auth scheme is case-insensitive ("Bearer",
	// "bearer", "BEARER" are equivalent); only the scheme is folded, the
	// token itself is compared byte-for-byte in constant time.
	if len(header) <= len(bearerPrefix) || !strings.EqualFold(header[:len(bearerPrefix)], bearerPrefix) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(header[len(bearerPrefix):]), []byte(token)) == 1
}

// requireAuth wraps an endpoint that must be protected when a token is set.
// /healthz and /metrics are intentionally left unauthenticated: they expose no
// render capability and are needed by local health probes and scrapers.
func (h *handler) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	if h.authToken == "" {
		return next
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r.Header.Get("Authorization"), h.authToken) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="otonashi-render"`)
			writeError(w, &api.Error{Code: api.CodeUnauthorized, Message: "unauthorized"})
			return
		}
		next(w, r)
	}
}
