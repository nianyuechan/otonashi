package observability

import (
	"net"
	"runtime"
	"sync"
	"testing"
)

// A failed listen must leave the caller's sampling settings untouched: the
// sampling rates are only enabled after the listener exists, and the error
// path must not reset whatever the caller installed.
func TestStartPprofListenFailureKeepsCallerSamplingSettings(t *testing.T) {
	previous := runtime.SetMutexProfileFraction(7)
	defer runtime.SetMutexProfileFraction(previous)

	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close()

	if _, err := StartPprof(blocker.Addr().String()); err == nil {
		t.Fatal("StartPprof() succeeded on an occupied port")
	}
	if got := runtime.SetMutexProfileFraction(-1); got != 7 {
		t.Fatalf("mutex profile fraction = %d after failed listen, want the caller's 7 preserved", got)
	}
}

// stop() is idempotent and safe under concurrent calls: repeated calls must
// not zero sampling settings installed after the first stop.
func TestStartPprofStopIsIdempotentAndKeepsLaterSampling(t *testing.T) {
	original := runtime.SetMutexProfileFraction(-1)
	defer runtime.SetMutexProfileFraction(original)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()

	stop, err := StartPprof(addr)
	if err != nil {
		t.Skipf("pprof listen unavailable on %s: %v", addr, err)
	}
	if got := runtime.SetMutexProfileFraction(-1); got != 100 {
		stop()
		t.Fatalf("mutex profile fraction after start = %d, want 100", got)
	}
	stop()
	if got := runtime.SetMutexProfileFraction(-1); got != 0 {
		t.Fatalf("mutex profile fraction after stop = %d, want 0", got)
	}
	// A later caller installs its own sampling; repeated or concurrent stop
	// calls must not wipe it again.
	runtime.SetMutexProfileFraction(9)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			stop()
		}()
	}
	wg.Wait()
	if got := runtime.SetMutexProfileFraction(-1); got != 9 {
		t.Fatalf("mutex profile fraction after repeated stop = %d, want 9 preserved", got)
	}
}
