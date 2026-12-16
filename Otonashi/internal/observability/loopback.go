package observability

import (
	"fmt"
	"net"
)

// ValidateLoopbackAddr reports whether addr resolves to a loopback TCP
// address. Debug and status endpoints must never listen beyond the local
// machine, so wildcard addresses (0.0.0.0, ::, empty host) and any host that
// resolves to a non-loopback address are rejected.
func ValidateLoopbackAddr(addr string) error {
	_, err := resolveLoopbackAddr(addr)
	return err
}

// resolveLoopbackAddr resolves addr once and returns the concrete TCP address.
// Callers reuse the result for net.ListenTCP so validation and binding cannot
// disagree after a DNS change.
func resolveLoopbackAddr(addr string) (*net.TCPAddr, error) {
	if addr == "" {
		return nil, fmt.Errorf("address is empty")
	}
	tcpAddr, err := net.ResolveTCPAddr("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("address %s: %w", addr, err)
	}
	if tcpAddr.IP == nil || !tcpAddr.IP.IsLoopback() {
		return nil, fmt.Errorf("address %s must resolve to loopback (127.0.0.0/8 or ::1), got %s", addr, tcpAddr)
	}
	return tcpAddr, nil
}

// ListenLoopback binds addr after proving it resolves to a loopback address.
// The resolved TCP address is reused for the bind, so the check and the
// listener cannot disagree. Debug, status and control servers all use this
// entry point instead of duplicating the loopback policy.
func ListenLoopback(addr string) (net.Listener, error) {
	tcpAddr, err := resolveLoopbackAddr(addr)
	if err != nil {
		return nil, err
	}
	listener, err := net.ListenTCP("tcp", tcpAddr)
	if err != nil {
		return nil, fmt.Errorf("listen %s: %w", addr, err)
	}
	return listener, nil
}
