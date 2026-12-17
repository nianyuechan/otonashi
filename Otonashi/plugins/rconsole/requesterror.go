package rconsole

import (
	"context"
	"errors"
	"net"
	"strings"
)

// requestFailureReason reduces a transport error to a fixed diagnostic label.
// Logs and returned errors must never echo the request URL (which can carry a
// query string or token) or proxy credentials, so only the class is kept.
func requestFailureReason(err error) string {
	if err == nil {
		return "unknown error"
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "timeout"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	message := strings.ToLower(err.Error())
	switch {
	case strings.Contains(message, "proxyconnect"), strings.Contains(message, "proxy connect"):
		return "proxy connection failed"
	case strings.Contains(message, "connection refused"),
		strings.Contains(message, "actively refused"),
		strings.Contains(message, "connectex: no connection"):
		return "connection refused"
	case strings.Contains(message, "no such host"),
		strings.Contains(message, "server misbehaving"),
		strings.Contains(message, "name resolution"):
		return "dns lookup failed"
	case strings.Contains(message, "certificate"),
		strings.Contains(message, "x509"),
		strings.Contains(message, "tls handshake"):
		return "tls handshake failed"
	default:
		return "network request failed"
	}
}
