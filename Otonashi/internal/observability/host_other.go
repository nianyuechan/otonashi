//go:build !windows && !linux

package observability

import "runtime"

// The fallback collector only reports the logical core count. Everything
// else stays at its zero value: the UI then renders the generic
// "N 核处理器" label and empty memory and process numbers.
func hostReadRaw() hostRawSample {
	return hostRawSample{
		Cores: runtime.NumCPU(),
	}
}
