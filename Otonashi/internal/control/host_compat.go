package control

// The host sampler lives in internal/observability so the read-only web control
// plane and the #椰奶状态 cards share one collector instead of sampling twice
// (ADR 0026 §4). These aliases keep every existing control JSON shape, option
// and test unchanged; only the package that owns the logic moved.

import (
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/observability"
)

type hostSnapshot = observability.HostSnapshot
type hostCPUView = observability.HostCPUView
type hostMemoryView = observability.HostMemoryView
type hostProcessView = observability.HostProcessView
type hostSampler = observability.HostSampler

// newHostSampler stays as a package-local constructor so the control plane can
// build its own sampler when the application does not inject one (tests and
// standalone use).
func newHostSampler(now func() time.Time) *hostSampler {
	return observability.NewHostSampler(now)
}
