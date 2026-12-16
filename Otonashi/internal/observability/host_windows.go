//go:build windows

package observability

import (
	"encoding/binary"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

// The Windows collector only uses the standard library. Every Win32 entry
// point is resolved once through the system DLL search path and every call
// is allowed to fail: a failed call degrades to a zero value instead of
// panicking, so a locked-down machine still renders a host card.

const (
	// hostWindowsProcessorPerformanceClass is the
	// SystemProcessorPerformanceInformation information class of
	// NtQuerySystemInformation.
	hostWindowsProcessorPerformanceClass = 8
	// hostWindowsCoreRecordSize is the size of one
	// SYSTEM_PROCESSOR_PERFORMANCE_INFORMATION record: IdleTime, KernelTime,
	// UserTime, DpcTime, InterruptTime and Irql, each a LARGE_INTEGER
	// (100ns units).
	hostWindowsCoreRecordSize = 48
)

// Registry constants for the processor name lookup.
const (
	hostWindowsHKEYLocalMachine = 0x80000002
	hostWindowsKeyRead          = 0x20019
	hostWindowsRegSZ            = 1
	hostWindowsRegExpandSZ      = 2
)

// hostWindowsProc is a resolved Win32 entry point. A procedure that cannot
// be resolved is kept as an error instead of panicking: syscall.LazyProc.Call
// panics when the export is missing, which is not acceptable inside a
// sampler that runs on every status request.
type hostWindowsProc struct {
	addr uintptr
	err  error
}

// hostWindowsResolve resolves one procedure of a system DLL.
func hostWindowsResolve(dll *syscall.LazyDLL, name string) hostWindowsProc {
	proc := dll.NewProc(name)
	if err := proc.Find(); err != nil {
		return hostWindowsProc{err: err}
	}
	return hostWindowsProc{addr: proc.Addr()}
}

// call invokes the procedure. It reports false when the entry point is
// unavailable, so the caller can fall back to another source.
func (p hostWindowsProc) call(args ...uintptr) (uintptr, bool) {
	if p.err != nil || p.addr == 0 {
		return 0, false
	}
	r1, _, _ := syscall.SyscallN(p.addr, args...)
	return r1, true
}

// ntdll.dll, kernel32.dll, advapi32.dll and psapi.dll are Windows KnownDLLs:
// the loader always maps them from System32, so the normal search path of
// syscall.NewLazyDLL cannot be hijacked by a DLL next to the executable.
var (
	hostWindowsNtdll  = syscall.NewLazyDLL("ntdll.dll")
	hostWindowsKernel = syscall.NewLazyDLL("kernel32.dll")
	hostWindowsAdvapi = syscall.NewLazyDLL("advapi32.dll")
	hostWindowsPsapi  = syscall.NewLazyDLL("psapi.dll")

	hostWindowsNtQuerySystemInformation = hostWindowsResolve(hostWindowsNtdll, "NtQuerySystemInformation")
	hostWindowsGetSystemTimes           = hostWindowsResolve(hostWindowsKernel, "GetSystemTimes")
	hostWindowsGlobalMemoryStatusEx     = hostWindowsResolve(hostWindowsKernel, "GlobalMemoryStatusEx")
	hostWindowsGetCurrentProcess        = hostWindowsResolve(hostWindowsKernel, "GetCurrentProcess")
	hostWindowsK32GetProcessMemoryInfo  = hostWindowsResolve(hostWindowsKernel, "K32GetProcessMemoryInfo")
	hostWindowsGetProcessMemoryInfo     = hostWindowsResolve(hostWindowsPsapi, "GetProcessMemoryInfo")
	hostWindowsRegOpenKeyExW            = hostWindowsResolve(hostWindowsAdvapi, "RegOpenKeyExW")
	hostWindowsRegQueryValueExW         = hostWindowsResolve(hostWindowsAdvapi, "RegQueryValueExW")
	hostWindowsRegCloseKey              = hostWindowsResolve(hostWindowsAdvapi, "RegCloseKey")
)

// hostWindowsCPUModel caches the processor name. The registry lookup is the
// most expensive part of a sample and the value never changes, so it runs
// once per process.
var (
	hostWindowsCPUModelOnce sync.Once
	hostWindowsCPUModel     string
)

// hostWindowsMemoryStatusEx mirrors MEMORYSTATUSEX.
type hostWindowsMemoryStatusEx struct {
	DwLength                uint32
	DwMemoryLoad            uint32
	UllTotalPhys            uint64
	UllAvailPhys            uint64
	UllTotalPageFile        uint64
	UllAvailPageFile        uint64
	UllTotalVirtual         uint64
	UllAvailVirtual         uint64
	UllAvailExtendedVirtual uint64
}

// hostWindowsProcessMemoryCounters mirrors PROCESS_MEMORY_COUNTERS.
type hostWindowsProcessMemoryCounters struct {
	Cb                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

// hostReadRaw collects one raw host reading on Windows.
//
// LoadAvg stays nil: Windows has no load average counter and a fake
// 0.00 / 0.00 / 0.00 would be a lie.
func hostReadRaw() hostRawSample {
	sample := hostRawSample{
		Cores:    runtime.NumCPU(),
		CPUModel: hostWindowsCPUModelName(),
	}
	sample.Busy, sample.Total, sample.CoreBusy, sample.CoreTotal = hostWindowsCPUCounters(sample.Cores)
	sample.MemTotal, sample.MemAvail = hostWindowsMemory()
	sample.ProcRSS = hostWindowsProcessRSS()
	return sample
}

// hostWindowsCPUCounters returns the CPU counters of the whole machine. It
// prefers the per-core array and falls back to the overall GetSystemTimes
// counters when the per-core array is unusable.
func hostWindowsCPUCounters(cores int) (busy, total uint64, coreBusy, coreTotal []uint64) {
	if cores <= 0 {
		cores = 1
	}
	if busy, total, coreBusy, coreTotal, ok := hostWindowsPerCoreCounters(cores); ok {
		return busy, total, coreBusy, coreTotal
	}
	busy, total, ok := hostWindowsOverallTimes()
	if !ok {
		return 0, 0, nil, nil
	}
	return busy, total, nil, nil
}

// hostWindowsPerCoreCounters reads the per-core counters through
// NtQuerySystemInformation(SystemProcessorPerformanceInformation).
//
// The buffer holds one 48 byte record per core. The exact size is tried
// first because some Windows builds reject an oversized buffer, and a padded
// buffer is tried afterwards for the builds that accept one.
func hostWindowsPerCoreCounters(cores int) (uint64, uint64, []uint64, []uint64, bool) {
	need := cores * hostWindowsCoreRecordSize
	for _, size := range []int{need, need + hostWindowsCoreRecordSize} {
		buf := make([]byte, size)
		var retLen uint32
		status, ok := hostWindowsNtQuerySystemInformation.call(
			uintptr(hostWindowsProcessorPerformanceClass),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)),
			uintptr(unsafe.Pointer(&retLen)),
		)
		runtime.KeepAlive(buf)
		if !ok || status != 0 {
			continue
		}
		// The returned length must describe exactly one record per core.
		if int(retLen) < need || int(retLen)/hostWindowsCoreRecordSize != cores {
			continue
		}
		coreBusy := make([]uint64, cores)
		coreTotal := make([]uint64, cores)
		var busy, total uint64
		for i := 0; i < cores; i++ {
			offset := i * hostWindowsCoreRecordSize
			idle := binary.LittleEndian.Uint64(buf[offset:])
			kernel := binary.LittleEndian.Uint64(buf[offset+8:])
			user := binary.LittleEndian.Uint64(buf[offset+16:])
			times := hostWindowsCoreTimes(idle, kernel, user)
			coreBusy[i] = times.Busy
			coreTotal[i] = times.Total
			busy += times.Busy
			total += times.Total
		}
		if total == 0 {
			continue
		}
		return busy, total, coreBusy, coreTotal, true
	}
	return 0, 0, nil, nil, false
}

// hostWindowsOverallTimes reads the machine wide CPU counters through
// GetSystemTimes. The counters are FILETIME values, that is 100ns units,
// like the per-core records.
func hostWindowsOverallTimes() (uint64, uint64, bool) {
	var idle, kernel, user int64
	ret, ok := hostWindowsGetSystemTimes.call(
		uintptr(unsafe.Pointer(&idle)),
		uintptr(unsafe.Pointer(&kernel)),
		uintptr(unsafe.Pointer(&user)),
	)
	runtime.KeepAlive(&idle)
	runtime.KeepAlive(&kernel)
	runtime.KeepAlive(&user)
	if !ok || ret == 0 {
		return 0, 0, false
	}
	times := hostWindowsCoreTimes(uint64(idle), uint64(kernel), uint64(user))
	return times.Busy, times.Total, true
}

// hostWindowsMemory reads the physical memory counters through
// GlobalMemoryStatusEx.
func hostWindowsMemory() (uint64, uint64) {
	status := hostWindowsMemoryStatusEx{
		DwLength: uint32(unsafe.Sizeof(hostWindowsMemoryStatusEx{})),
	}
	ret, ok := hostWindowsGlobalMemoryStatusEx.call(uintptr(unsafe.Pointer(&status)))
	runtime.KeepAlive(&status)
	if !ok || ret == 0 {
		return 0, 0
	}
	return status.UllTotalPhys, status.UllAvailPhys
}

// hostWindowsProcessRSS reads the working set of the current process. It
// uses the pseudo handle from GetCurrentProcess, so no extra process
// permission is requested.
func hostWindowsProcessRSS() uint64 {
	handle, ok := hostWindowsGetCurrentProcess.call()
	if !ok || handle == 0 {
		return 0
	}
	counters := hostWindowsProcessMemoryCounters{
		Cb: uint32(unsafe.Sizeof(hostWindowsProcessMemoryCounters{})),
	}
	ret, ok := hostWindowsK32GetProcessMemoryInfo.call(
		handle,
		uintptr(unsafe.Pointer(&counters)),
		uintptr(counters.Cb),
	)
	runtime.KeepAlive(&counters)
	if ok && ret != 0 {
		return uint64(counters.WorkingSetSize)
	}
	// Fallback for the Windows builds that do not export
	// K32GetProcessMemoryInfo from kernel32.
	fallback := hostWindowsProcessMemoryCounters{
		Cb: uint32(unsafe.Sizeof(hostWindowsProcessMemoryCounters{})),
	}
	ret, ok = hostWindowsGetProcessMemoryInfo.call(
		handle,
		uintptr(unsafe.Pointer(&fallback)),
		uintptr(fallback.Cb),
	)
	runtime.KeepAlive(&fallback)
	if !ok || ret == 0 {
		return 0
	}
	return uint64(fallback.WorkingSetSize)
}

// hostWindowsCPUModelName returns the processor name, reading it from the
// registry on the first call only.
func hostWindowsCPUModelName() string {
	hostWindowsCPUModelOnce.Do(func() {
		hostWindowsCPUModel = hostWindowsReadCPUModel()
	})
	return hostWindowsCPUModel
}

// hostWindowsReadCPUModel reads
// HKLM\HARDWARE\DESCRIPTION\System\CentralProcessor\0\ProcessorNameString.
// Every failure returns an empty string: the UI then falls back to
// "N 核处理器".
func hostWindowsReadCPUModel() string {
	subKey, err := syscall.UTF16PtrFromString(`HARDWARE\DESCRIPTION\System\CentralProcessor\0`)
	if err != nil {
		return ""
	}
	valueName, err := syscall.UTF16PtrFromString("ProcessorNameString")
	if err != nil {
		return ""
	}
	var hKey syscall.Handle
	ret, ok := hostWindowsRegOpenKeyExW.call(
		uintptr(hostWindowsHKEYLocalMachine),
		uintptr(unsafe.Pointer(subKey)),
		0,
		uintptr(hostWindowsKeyRead),
		uintptr(unsafe.Pointer(&hKey)),
	)
	runtime.KeepAlive(subKey)
	if !ok || ret != 0 {
		return ""
	}
	defer func() {
		_, _ = hostWindowsRegCloseKey.call(uintptr(hKey))
	}()

	// The exported RegQueryValueExW carries the size pointer in its sixth
	// slot. The third slot is the duplicated lpcbData of the documented
	// signature: leaving it NULL is the only shape the export accepts,
	// every other combination fails with ERROR_INVALID_PARAMETER.
	var size uint32
	ret, ok = hostWindowsRegQueryValueExW.call(
		uintptr(hKey),
		uintptr(unsafe.Pointer(valueName)),
		0,
		0,
		0,
		uintptr(unsafe.Pointer(&size)),
	)
	runtime.KeepAlive(valueName)
	if !ok || ret != 0 || size == 0 {
		return ""
	}

	// The value is REG_SZ: UTF-16 with a terminating null.
	buf := make([]uint16, size/2+1)
	capacity := uint32(len(buf) * 2)
	var valueType uint32
	ret, ok = hostWindowsRegQueryValueExW.call(
		uintptr(hKey),
		uintptr(unsafe.Pointer(valueName)),
		0,
		uintptr(unsafe.Pointer(&valueType)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&capacity)),
	)
	runtime.KeepAlive(valueName)
	runtime.KeepAlive(buf)
	if !ok || ret != 0 {
		return ""
	}
	if valueType != hostWindowsRegSZ && valueType != hostWindowsRegExpandSZ {
		return ""
	}
	// The size slot holds the length of the value that was written.
	length := int(capacity) / 2
	if length > len(buf) {
		length = len(buf)
	}
	return strings.TrimSpace(syscall.UTF16ToString(buf[:length]))
}
