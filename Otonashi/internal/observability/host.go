package observability

import (
	"os"
	"runtime"
	"sync"
	"time"
)

// hostMinSampleInterval is the smallest window between two full platform
// samples. Without it a burst of /api/host requests would measure CPU usage
// over a few milliseconds and report 0% or 100% at random.
const hostMinSampleInterval = 400 * time.Millisecond

// hostActiveCoreThreshold is the per-core usage that counts as an active core.
const hostActiveCoreThreshold = 15.0

// HostSnapshot is the read-only host view exposed by the authenticated control
// plane. Every field is a number or a hardware string: no hostname, no user
// name, no path, no command line and no network address ever appears here.
type HostSnapshot struct {
	CPU       HostCPUView     `json:"cpu"`
	Memory    HostMemoryView  `json:"memory"`
	Process   HostProcessView `json:"process"`
	SampledAt string          `json:"sampled_at"`
}

type HostCPUView struct {
	Model          string    `json:"model"`
	LogicalCores   int       `json:"logical_cores"`
	ActiveCores    int       `json:"active_cores"`
	UsagePercent   float64   `json:"usage_percent"`
	PerCorePercent []float64 `json:"per_core_percent"`
	LoadAvg        []float64 `json:"load_avg,omitempty"`
}

type HostMemoryView struct {
	TotalBytes      uint64  `json:"total_bytes"`
	UsedBytes       uint64  `json:"used_bytes"`
	FreeBytes       uint64  `json:"free_bytes"`
	OtherUsedBytes  uint64  `json:"other_used_bytes"`
	ProcessRSSBytes uint64  `json:"process_rss_bytes"`
	UsagePercent    float64 `json:"usage_percent"`
}

type HostProcessView struct {
	PID            int    `json:"pid"`
	GoVersion      string `json:"go_version"`
	OS             string `json:"os"`
	Arch           string `json:"arch"`
	RSSBytes       uint64 `json:"rss_bytes"`
	HeapAllocBytes uint64 `json:"heap_alloc_bytes"`
	HeapSysBytes   uint64 `json:"heap_sys_bytes"`
	Goroutines     int    `json:"goroutines"`
	NumGC          uint32 `json:"num_gc"`
}

// hostRawSample is one raw platform reading. The per-platform files fill it
// in; everything derived from it lives in this file so the derivation stays
// testable on every platform.
type hostRawSample struct {
	// CPUModel is the processor name. It is empty when the platform cannot
	// read it; the UI then falls back to "N 核处理器".
	CPUModel string
	// Cores is the number of logical cores.
	Cores int
	// Busy and Total are the whole-CPU counters.
	Busy  uint64
	Total uint64
	// CoreBusy and CoreTotal are the per-core counters. They are empty when
	// the platform cannot provide them.
	CoreBusy  []uint64
	CoreTotal []uint64
	// LoadAvg holds the 1/5/15 minute load average on Unix. It stays nil on
	// Windows: the platform has no such counter and a fake 0.00 would be a
	// lie.
	LoadAvg []float64
	// MemTotal and MemAvail are the physical memory counters.
	MemTotal uint64
	MemAvail uint64
	// ProcRSS is the working set of the current process.
	ProcRSS uint64
}

// hostCounterSample is a pair of monotonic CPU counters.
type hostCounterSample struct {
	Busy  uint64
	Total uint64
}

// hostUsageBetween computes the busy percentage between two CPU counter
// readings. A reversed window or an empty window yields 0 instead of a
// negative or NaN value, and the result is clamped to [0, 100].
func hostUsageBetween(prev, cur hostCounterSample) float64 {
	if cur.Total < prev.Total || cur.Busy < prev.Busy {
		return 0
	}
	deltaTotal := cur.Total - prev.Total
	deltaBusy := cur.Busy - prev.Busy
	if deltaTotal == 0 {
		return 0
	}
	if deltaBusy >= deltaTotal {
		return 100
	}
	return float64(deltaBusy) / float64(deltaTotal) * 100
}

// hostWindowsCoreTimes converts raw Windows per-core counters into the busy
// and total pair used by the sampler.
//
// Windows KernelTime already includes IdleTime, so the busy part is
// (KernelTime - IdleTime) + UserTime and the total is KernelTime + UserTime.
// Summing Idle + Kernel + User would count the idle time twice and report a
// permanently idle CPU.
func hostWindowsCoreTimes(idle, kernel, user uint64) hostCounterSample {
	total := kernel + user
	var busy uint64
	if kernel > idle {
		busy = kernel - idle
	}
	busy += user
	return hostCounterSample{Busy: busy, Total: total}
}

// hostOtherUsedBytes returns the used memory that does not belong to this
// process. It never underflows: when the process working set is larger than
// the used memory (possible with a partial or stale reading) the result is 0.
func hostOtherUsedBytes(used, processRSS uint64) uint64 {
	if used <= processRSS {
		return 0
	}
	return used - processRSS
}

// hostCountActiveCores counts the cores whose usage reaches the threshold.
func hostCountActiveCores(perCore []float64, threshold float64) int {
	count := 0
	for _, value := range perCore {
		if value >= threshold {
			count++
		}
	}
	return count
}

// hostCoreSamples converts the per-core counters into counter pairs. It
// returns nil when the two slices disagree, because a mismatched pair would
// compare unrelated counters.
func hostCoreSamples(raw hostRawSample) []hostCounterSample {
	if len(raw.CoreBusy) == 0 || len(raw.CoreBusy) != len(raw.CoreTotal) {
		return nil
	}
	out := make([]hostCounterSample, len(raw.CoreBusy))
	for i := range raw.CoreBusy {
		out[i] = hostCounterSample{Busy: raw.CoreBusy[i], Total: raw.CoreTotal[i]}
	}
	return out
}

// HostSampler turns raw platform readings into host snapshots. It is owned by
// the control plane server, starts no goroutine of its own and answers
// requests on demand.
type HostSampler struct {
	mu          sync.Mutex
	now         func() time.Time
	read        func() hostRawSample
	minInterval time.Duration

	prevTotal    hostCounterSample
	prevCores    []hostCounterSample
	haveBaseline bool

	cached   *HostSnapshot
	cachedAt time.Time
}

func NewHostSampler(now func() time.Time) *HostSampler {
	if now == nil {
		now = time.Now
	}
	return &HostSampler{now: now, read: hostReadRaw, minInterval: hostMinSampleInterval}
}

// prime captures the first CPU baseline. It runs synchronously inside
// Server.Start so the first request already measures a real interval instead
// of a zero-length one, and it starts no background timer.
func (s *HostSampler) Prime() {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw := s.read()
	s.prevTotal = hostCounterSample{Busy: raw.Busy, Total: raw.Total}
	s.prevCores = hostCoreSamples(raw)
	s.haveBaseline = true
}

// Snapshot returns the current host view. Inside the minimum interval it
// reuses the cached snapshot, so a burst of requests cannot report a usage
// measured over a few milliseconds.
func (s *HostSampler) Snapshot() *HostSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if s.cached != nil && now.Sub(s.cachedAt) < s.minInterval {
		return s.cached
	}
	raw := s.read()
	snapshot := s.build(raw, now)
	s.prevTotal = hostCounterSample{Busy: raw.Busy, Total: raw.Total}
	s.prevCores = hostCoreSamples(raw)
	s.haveBaseline = true
	s.cached = snapshot
	s.cachedAt = now
	return snapshot
}

// build derives the public snapshot from one raw reading.
func (s *HostSampler) build(raw hostRawSample, now time.Time) *HostSnapshot {
	cores := raw.Cores
	if cores <= 0 {
		cores = runtime.NumCPU()
	}
	coreSamples := hostCoreSamples(raw)
	perCore := make([]float64, 0, len(coreSamples))
	for i, sample := range coreSamples {
		value := 0.0
		if s.haveBaseline && len(s.prevCores) == len(coreSamples) {
			value = hostUsageBetween(s.prevCores[i], sample)
		}
		perCore = append(perCore, value)
	}
	usage := 0.0
	if s.haveBaseline {
		usage = hostUsageBetween(s.prevTotal, hostCounterSample{Busy: raw.Busy, Total: raw.Total})
	}

	memTotal := raw.MemTotal
	memAvail := raw.MemAvail
	var memUsed uint64
	if memTotal > memAvail {
		memUsed = memTotal - memAvail
	}
	memUsage := 0.0
	if memTotal > 0 {
		memUsage = float64(memUsed) / float64(memTotal) * 100
	}

	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)

	return &HostSnapshot{
		CPU: HostCPUView{
			Model:          raw.CPUModel,
			LogicalCores:   cores,
			ActiveCores:    hostCountActiveCores(perCore, hostActiveCoreThreshold),
			UsagePercent:   usage,
			PerCorePercent: perCore,
			LoadAvg:        raw.LoadAvg,
		},
		Memory: HostMemoryView{
			TotalBytes:      memTotal,
			UsedBytes:       memUsed,
			FreeBytes:       memAvail,
			OtherUsedBytes:  hostOtherUsedBytes(memUsed, raw.ProcRSS),
			ProcessRSSBytes: raw.ProcRSS,
			UsagePercent:    memUsage,
		},
		Process: HostProcessView{
			PID:            os.Getpid(),
			GoVersion:      runtime.Version(),
			OS:             runtime.GOOS,
			Arch:           runtime.GOARCH,
			RSSBytes:       raw.ProcRSS,
			HeapAllocBytes: stats.HeapAlloc,
			HeapSysBytes:   stats.HeapSys,
			Goroutines:     runtime.NumGoroutine(),
			NumGC:          stats.NumGC,
		},
		SampledAt: now.UTC().Format(time.RFC3339),
	}
}
