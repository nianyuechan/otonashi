package renderer

import (
	"net"
	"sync"
)

// egressSinkhole is a loopback TCP listener used as Chromium's HTTP proxy when
// page network egress is denied. It accepts every connection and closes it
// immediately without reading or forwarding anything, so http(s), ws(s) and
// worker-initiated requests fail before any packet reaches their destination.
//
// Why a process-wide proxy is needed:
//   - CDP Fetch interception never sees WebSocket handshakes at all.
//   - Network.setBlockedURLs covers the page target but not dedicated workers
//     spawned from the page; a worker can open a WebSocket that reaches the
//     network even while the page-level blocklist is active.
//   - Chromium's proxy settings are process-wide, so they also apply to worker
//     targets. The listener address is bound on 127.0.0.1 with port 0, which
//     keeps the proxy local and unique per renderer process.
type egressSinkhole struct {
	listener net.Listener
	once     sync.Once
}

func newEgressSinkhole() (*egressSinkhole, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	sinkhole := &egressSinkhole{listener: listener}
	go sinkhole.serve()
	return sinkhole, nil
}

// proxyURL is the value passed to Chromium's --proxy-server flag.
func (s *egressSinkhole) proxyURL() string {
	return "http://" + s.listener.Addr().String()
}

func (s *egressSinkhole) serve() {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		// Close without reading the proxy request. Chromium observes an empty
		// response and fails the request locally; nothing is forwarded.
		_ = conn.Close()
	}
}

// Close stops accepting new connections. The browser must be cancelled first;
// in-flight connections are already closed by serve.
func (s *egressSinkhole) Close() error {
	var err error
	s.once.Do(func() {
		err = s.listener.Close()
	})
	return err
}
