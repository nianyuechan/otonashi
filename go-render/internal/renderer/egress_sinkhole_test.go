package renderer

import (
	"net"
	"strings"
	"testing"
	"time"
)

func TestEgressSinkholeAcceptsAndClosesWithoutForwarding(t *testing.T) {
	sinkhole, err := newEgressSinkhole()
	if err != nil {
		t.Fatalf("start sinkhole: %v", err)
	}
	defer sinkhole.Close()

	address := strings.TrimPrefix(sinkhole.proxyURL(), "http://")
	conn, err := net.DialTimeout("tcp", address, time.Second)
	if err != nil {
		t.Fatalf("dial sinkhole: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.Write([]byte("CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n")); err != nil {
		// A reset instead of an orderly close is still a refusal; the point is
		// that no proxy response and no forwarded request can be observed.
		t.Logf("write to closed sinkhole ended with %v", err)
	}
	buffer := make([]byte, 32)
	if _, err := conn.Read(buffer); err == nil {
		t.Fatal("sinkhole returned data, want connection closed without a proxy response")
	}
}

func TestEgressSinkholeProxyURLIsLoopback(t *testing.T) {
	sinkhole, err := newEgressSinkhole()
	if err != nil {
		t.Fatalf("start sinkhole: %v", err)
	}
	defer sinkhole.Close()
	url := sinkhole.proxyURL()
	if !strings.HasPrefix(url, "http://127.0.0.1:") {
		t.Fatalf("proxy URL = %q, want loopback http proxy", url)
	}
	if strings.HasSuffix(url, ":0") {
		t.Fatalf("proxy URL = %q, want a bound port", url)
	}
}

func TestEgressSinkholeCloseIsIdempotent(t *testing.T) {
	sinkhole, err := newEgressSinkhole()
	if err != nil {
		t.Fatalf("start sinkhole: %v", err)
	}
	address := strings.TrimPrefix(sinkhole.proxyURL(), "http://")
	if err := sinkhole.Close(); err != nil {
		t.Fatalf("first close: %v", err)
	}
	if err := sinkhole.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if conn, err := net.DialTimeout("tcp", address, 200*time.Millisecond); err == nil {
		_ = conn.Close()
		t.Fatalf("sinkhole still accepts connections after Close")
	}
}
