//go:build linux

package observability

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

// The Linux collector only reads /proc. Every read may fail, in which case
// the corresponding counter stays zero instead of panicking.

// hostLinuxCPUModel caches the processor name. The value never changes at
// runtime and /proc/cpuinfo is the largest file of the collection, so it is
// read once per process.
var (
	hostLinuxCPUModelOnce sync.Once
	hostLinuxCPUModel     string
)

// hostReadRaw collects one raw host reading on Linux.
func hostReadRaw() hostRawSample {
	sample := hostRawSample{
		Cores:    runtime.NumCPU(),
		CPUModel: hostLinuxCPUModelName(),
	}
	busy, total, coreBusy, coreTotal, haveTotal := hostLinuxCPUCounters(sample.Cores)
	sample.Busy, sample.Total = busy, total
	sample.CoreBusy, sample.CoreTotal = coreBusy, coreTotal
	if !haveTotal {
		// No aggregate line in /proc/stat: rebuild the whole-CPU counters
		// from the per-core ones.
		for i := range coreBusy {
			sample.Busy += coreBusy[i]
			sample.Total += coreTotal[i]
		}
	}
	sample.LoadAvg = hostLinuxLoadAvg()
	sample.MemTotal, sample.MemAvail = hostLinuxMemory()
	sample.ProcRSS = hostLinuxProcessRSS()
	return sample
}

// hostLinuxCPUCounters parses /proc/stat.
//
// The first line is the machine wide counter, the following "cpuN" lines are
// the per-core counters. The fields are, in order: user, nice, system, idle,
// iowait, irq, softirq, steal, guest, guest_nice. guest and guest_nice are
// already part of user and nice, so they are not counted again.
func hostLinuxCPUCounters(cores int) (uint64, uint64, []uint64, []uint64, bool) {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0, nil, nil, false
	}
	type coreCounters struct {
		busy  uint64
		total uint64
	}
	var busy, total uint64
	haveTotal := false
	perCore := make(map[int]coreCounters)

	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		label := fields[0]
		values := hostLinuxStatValues(fields[1:])
		coreBusy, coreTotal := hostLinuxAggregate(values)
		if label == "cpu" {
			busy, total = coreBusy, coreTotal
			haveTotal = true
			continue
		}
		if !strings.HasPrefix(label, "cpu") {
			continue
		}
		index, err := strconv.Atoi(strings.TrimPrefix(label, "cpu"))
		if err != nil || index < 0 {
			continue
		}
		perCore[index] = coreCounters{busy: coreBusy, total: coreTotal}
	}

	if len(perCore) == 0 {
		return busy, total, nil, nil, haveTotal
	}
	maxIndex := -1
	for index := range perCore {
		if index > maxIndex {
			maxIndex = index
		}
	}
	if maxIndex+1 < cores {
		// The kernel reports fewer processors than the runtime sees. The
		// per-core arrays would not line up with the logical core count, so
		// they are dropped instead of being padded with fake idle cores.
		return busy, total, nil, nil, haveTotal
	}
	coreBusy := make([]uint64, cores)
	coreTotal := make([]uint64, cores)
	for i := 0; i < cores; i++ {
		counter, ok := perCore[i]
		if !ok {
			continue
		}
		coreBusy[i] = counter.busy
		coreTotal[i] = counter.total
	}
	return busy, total, coreBusy, coreTotal, haveTotal
}

// hostLinuxStatValues reads the first eight numeric fields of a /proc/stat
// line. A field that is not a number stops the scan and the rest stays zero.
func hostLinuxStatValues(fields []string) [8]uint64 {
	var out [8]uint64
	for i := 0; i < len(fields) && i < len(out); i++ {
		value, err := strconv.ParseUint(fields[i], 10, 64)
		if err != nil {
			break
		}
		out[i] = value
	}
	return out
}

// hostLinuxAggregate turns the raw fields into the busy and total counters.
// busy excludes idle and iowait: iowait is not CPU work.
func hostLinuxAggregate(values [8]uint64) (busy, total uint64) {
	user := values[0]
	nice := values[1]
	system := values[2]
	idle := values[3]
	iowait := values[4]
	irq := values[5]
	softirq := values[6]
	steal := values[7]
	total = user + nice + system + idle + iowait + irq + softirq + steal
	busy = user + nice + system + irq + softirq + steal
	return busy, total
}

// hostLinuxLoadAvg reads the 1, 5 and 15 minute load averages from
// /proc/loadavg.
func hostLinuxLoadAvg() []float64 {
	data, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return nil
	}
	fields := strings.Fields(string(data))
	if len(fields) < 3 {
		return nil
	}
	out := make([]float64, 0, 3)
	for _, field := range fields[:3] {
		value, err := strconv.ParseFloat(field, 64)
		if err != nil {
			return nil
		}
		out = append(out, value)
	}
	return out
}

// hostLinuxCPUModelName returns the processor name, reading it from
// /proc/cpuinfo on the first call only.
func hostLinuxCPUModelName() string {
	hostLinuxCPUModelOnce.Do(func() {
		hostLinuxCPUModel = hostLinuxReadCPUModel()
	})
	return hostLinuxCPUModel
}

// hostLinuxReadCPUModel returns the value of the first "model name" entry of
// /proc/cpuinfo.
func hostLinuxReadCPUModel() string {
	data, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		name, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		if strings.TrimSpace(name) != "model name" {
			continue
		}
		return strings.TrimSpace(value)
	}
	return ""
}

// hostLinuxMemory reads the physical memory counters from /proc/meminfo.
// The values are reported in kB. MemAvailable is preferred; MemFree is the
// fallback for the kernels that do not report it.
func hostLinuxMemory() (uint64, uint64) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	var total, available, free uint64
	for _, line := range strings.Split(string(data), "\n") {
		key, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		fields := strings.Fields(value)
		if len(fields) == 0 {
			continue
		}
		amount, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			continue
		}
		switch strings.TrimSpace(key) {
		case "MemTotal":
			total = amount * 1024
		case "MemAvailable":
			available = amount * 1024
		case "MemFree":
			free = amount * 1024
		}
	}
	if available == 0 {
		available = free
	}
	return total, available
}

// hostLinuxProcessRSS reads the resident set size of the current process
// from /proc/self/statm. The second field is the resident page count.
func hostLinuxProcessRSS() uint64 {
	data, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(data))
	if len(fields) < 2 {
		return 0
	}
	pages, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil {
		return 0
	}
	return pages * uint64(os.Getpagesize())
}
