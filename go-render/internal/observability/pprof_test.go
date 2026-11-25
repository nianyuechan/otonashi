package observability

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestStartPprofDisabledWhenEmpty(t *testing.T) {
	bound, stop, err := StartPprof("")
	if err != nil {
		t.Fatalf("StartPprof(\"\") error = %v", err)
	}
	defer stop()
	if bound != "" {
		t.Fatalf("boundAddr = %q, want empty", bound)
	}
}

func TestStartPprofRejectsInvalidAndNonLoopbackAddresses(t *testing.T) {
	for _, addr := range []string{
		"bad-address-without-port",
		"0.0.0.0:6060",
		":6060",
		"[::]:6060",
		"192.0.2.1:6060",
		"[fe80::1]:6060",
	} {
		_, stop, err := StartPprof(addr)
		if err == nil {
			stop()
			t.Fatalf("StartPprof(%q) accepted invalid/non-loopback address", addr)
		}
	}
}

func TestStartPprofServesGoroutineAndHeapSnapshots(t *testing.T) {
	bound, stop, err := StartPprof("127.0.0.1:0")
	if err != nil {
		t.Fatalf("StartPprof() error = %v", err)
	}
	defer stop()

	client := &http.Client{Timeout: 5 * time.Second}
	for _, endpoint := range []string{
		"/debug/pprof/goroutine?debug=1",
		"/debug/pprof/heap?debug=1",
	} {
		resp, err := client.Get("http://" + bound + endpoint)
		if err != nil {
			t.Fatalf("GET %s failed: %v", endpoint, err)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d", endpoint, resp.StatusCode)
		}
		if readErr != nil || len(body) == 0 {
			t.Fatalf("GET %s empty body or read error: %v", endpoint, readErr)
		}
		if strings.Contains(endpoint, "goroutine") && !strings.Contains(string(body), "goroutine") {
			t.Fatalf("goroutine snapshot missing stack header: %q", string(body))
		}
	}

	stop()
	stop() // 幂等验证
}
