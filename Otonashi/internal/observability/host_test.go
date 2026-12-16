package observability

import (
	"encoding/json"
	"math"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

type hostFakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newHostFakeClock() *hostFakeClock {
	return &hostFakeClock{now: time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)}
}

func (c *hostFakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *hostFakeClock) Advance(delta time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(delta)
}

func hostAlmostEqual(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestHostUsageBetweenGuardsShortAndReversedWindows(t *testing.T) {
	cases := []struct {
		name string
		prev hostCounterSample
		cur  hostCounterSample
		want float64
	}{
		{"half busy", hostCounterSample{}, hostCounterSample{Busy: 50, Total: 100}, 50},
		{"zero window", hostCounterSample{Busy: 10, Total: 20}, hostCounterSample{Busy: 10, Total: 20}, 0},
		{"reversed window", hostCounterSample{Busy: 10, Total: 20}, hostCounterSample{Busy: 5, Total: 10}, 0},
		{"busy counter went backwards", hostCounterSample{Busy: 5, Total: 20}, hostCounterSample{Busy: 4, Total: 40}, 0},
		{"over one hundred percent", hostCounterSample{}, hostCounterSample{Busy: 300, Total: 100}, 100},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := hostUsageBetween(tc.prev, tc.cur); !hostAlmostEqual(got, tc.want) {
				t.Fatalf("usage = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestHostWindowsCoreTimesTreatsKernelAsIncludingIdle(t *testing.T) {
	// Windows KernelTime already contains IdleTime, so the busy part is
	// (Kernel - Idle) + User. The naive Idle + Kernel + User sum would report
	// a permanently idle CPU.
	sample := hostWindowsCoreTimes(60, 80, 20)
	if sample.Total != 100 {
		t.Fatalf("total = %d, want 100", sample.Total)
	}
	if sample.Busy != 40 {
		t.Fatalf("busy = %d, want 40", sample.Busy)
	}
	naive := uint64(60) + uint64(80) + uint64(20)
	if naive <= sample.Total {
		t.Fatalf("the naive sum must be larger than the real window, got %d", naive)
	}
	idle := hostWindowsCoreTimes(100, 100, 0)
	if idle.Busy != 0 || idle.Total != 100 {
		t.Fatalf("idle machine = busy %d total %d, want 0/100", idle.Busy, idle.Total)
	}
}

func TestHostOtherUsedBytesNeverUnderflows(t *testing.T) {
	if got := hostOtherUsedBytes(100, 40); got != 60 {
		t.Fatalf("other used = %d, want 60", got)
	}
	if got := hostOtherUsedBytes(40, 100); got != 0 {
		t.Fatalf("other used = %d, want 0 (no unsigned underflow)", got)
	}
	if got := hostOtherUsedBytes(100, 100); got != 0 {
		t.Fatalf("other used = %d, want 0", got)
	}
}

func TestHostCountActiveCoresUsesThreshold(t *testing.T) {
	perCore := []float64{0, 14.9, 15, 50, 99}
	if got := hostCountActiveCores(perCore, hostActiveCoreThreshold); got != 3 {
		t.Fatalf("active cores = %d, want 3", got)
	}
	if got := hostCountActiveCores(nil, hostActiveCoreThreshold); got != 0 {
		t.Fatalf("active cores = %d, want 0", got)
	}
}

func TestHostSamplerThrottlesToMinimumInterval(t *testing.T) {
	clock := newHostFakeClock()
	calls := 0
	sampler := NewHostSampler(clock.Now)
	sampler.read = func() hostRawSample {
		calls++
		return hostRawSample{Cores: 2, Busy: uint64(calls * 10), Total: uint64(calls * 100)}
	}
	sampler.Prime()
	if calls != 1 {
		t.Fatalf("prime took %d readings, want 1", calls)
	}
	first := sampler.Snapshot()
	if calls != 2 {
		t.Fatalf("first snapshot took %d readings, want 2", calls)
	}
	second := sampler.Snapshot()
	if calls != 2 {
		t.Fatalf("sampler re-read inside the minimum interval: %d readings", calls)
	}
	if second != first {
		t.Fatal("sampler returned a different snapshot inside the minimum interval")
	}
	clock.Advance(hostMinSampleInterval + time.Millisecond)
	third := sampler.Snapshot()
	if calls != 3 {
		t.Fatalf("sampler did not re-read past the minimum interval: %d readings", calls)
	}
	if third == first {
		t.Fatal("sampler returned the cached snapshot past the minimum interval")
	}
}

func TestHostSamplerStartsNoBackgroundGoroutine(t *testing.T) {
	sampler := NewHostSampler(time.Now)
	sampler.read = func() hostRawSample { return hostRawSample{Cores: 1} }
	before := runtime.NumGoroutine()
	for i := 0; i < 200; i++ {
		sampler.Snapshot()
	}
	after := runtime.NumGoroutine()
	if after > before+1 {
		t.Fatalf("host sampler started goroutines: %d -> %d", before, after)
	}
}

func TestHostSnapshotDerivesMemoryAndProcessViews(t *testing.T) {
	sampler := NewHostSampler(time.Now)
	sampler.read = func() hostRawSample {
		return hostRawSample{Cores: 2, Busy: 25, Total: 100, MemTotal: 1000, MemAvail: 400, ProcRSS: 200}
	}
	sampler.Prime()
	sampler.read = func() hostRawSample {
		return hostRawSample{Cores: 2, Busy: 50, Total: 200, MemTotal: 1000, MemAvail: 400, ProcRSS: 200}
	}
	snapshot := sampler.Snapshot()
	if snapshot.CPU.UsagePercent != 25 {
		t.Fatalf("cpu usage = %v, want 25", snapshot.CPU.UsagePercent)
	}
	if snapshot.CPU.LogicalCores != 2 {
		t.Fatalf("logical cores = %d, want 2", snapshot.CPU.LogicalCores)
	}
	if snapshot.Memory.UsedBytes != 600 || snapshot.Memory.FreeBytes != 400 {
		t.Fatalf("memory = used %d free %d", snapshot.Memory.UsedBytes, snapshot.Memory.FreeBytes)
	}
	if snapshot.Memory.OtherUsedBytes != 400 {
		t.Fatalf("other used = %d, want 400", snapshot.Memory.OtherUsedBytes)
	}
	if !hostAlmostEqual(snapshot.Memory.UsagePercent, 60) {
		t.Fatalf("memory usage = %v, want 60", snapshot.Memory.UsagePercent)
	}
	if snapshot.Process.PID != os.Getpid() {
		t.Fatalf("pid = %d, want %d", snapshot.Process.PID, os.Getpid())
	}
	if snapshot.Process.OS != runtime.GOOS || snapshot.Process.Arch != runtime.GOARCH {
		t.Fatalf("process platform = %s/%s", snapshot.Process.OS, snapshot.Process.Arch)
	}
	if snapshot.Process.GoVersion == "" || snapshot.Process.Goroutines <= 0 {
		t.Fatalf("process view = %+v", snapshot.Process)
	}
	if snapshot.SampledAt == "" {
		t.Fatal("sampled_at is empty")
	}
}

func TestHostSnapshotCarriesNoHostIdentity(t *testing.T) {
	sampler := NewHostSampler(time.Now)
	sampler.read = func() hostRawSample {
		return hostRawSample{Cores: 4, Busy: 10, Total: 100, MemTotal: 1024, MemAvail: 512, ProcRSS: 128}
	}
	sampler.Prime()
	encoded, err := json.Marshal(sampler.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	body := string(encoded)
	hostname, _ := os.Hostname()
	if hostname != "" && strings.Contains(body, hostname) {
		t.Fatal("host snapshot leaked the machine hostname")
	}
	executable, _ := os.Executable()
	if executable != "" && strings.Contains(body, executable) {
		t.Fatal("host snapshot leaked the executable path")
	}
	lowered := strings.ToLower(body)
	for _, forbidden := range []string{"hostname", "username", "executable", "command_line", "\"path\"", "mac", "ip_address"} {
		if strings.Contains(lowered, forbidden) {
			t.Fatalf("host snapshot leaked %q: %s", forbidden, body)
		}
	}
}

func TestHostSnapshotPerCoreMatchesLogicalCores(t *testing.T) {
	sampler := NewHostSampler(time.Now)
	sampler.read = func() hostRawSample {
		return hostRawSample{
			Cores: 3,
			Busy:  30, Total: 100,
			CoreBusy:  []uint64{10, 20, 30},
			CoreTotal: []uint64{100, 100, 100},
		}
	}
	sampler.Prime()
	sampler.read = func() hostRawSample {
		return hostRawSample{
			Cores: 3,
			Busy:  60, Total: 200,
			CoreBusy:  []uint64{30, 60, 90},
			CoreTotal: []uint64{200, 200, 200},
		}
	}
	snapshot := sampler.Snapshot()
	if len(snapshot.CPU.PerCorePercent) != snapshot.CPU.LogicalCores {
		t.Fatalf("per core = %d entries, logical cores = %d", len(snapshot.CPU.PerCorePercent), snapshot.CPU.LogicalCores)
	}
	want := []float64{20, 40, 60}
	for i, value := range snapshot.CPU.PerCorePercent {
		if !hostAlmostEqual(value, want[i]) {
			t.Fatalf("per core[%d] = %v, want %v", i, value, want[i])
		}
	}
	if snapshot.CPU.ActiveCores != 3 {
		t.Fatalf("active cores = %d, want 3", snapshot.CPU.ActiveCores)
	}
}
