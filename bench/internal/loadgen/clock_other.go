//go:build !windows

package loadgen

import "time"

func clockNow() int64 { return time.Now().UnixNano() }

func clockDuration(start, end int64) time.Duration {
	if end <= start {
		return 0
	}
	return time.Duration(end - start)
}

// clockTicks 把一段时长换算成同一时钟的计数单位；非 Windows 平台用纳秒。
func clockTicks(d time.Duration) int64 { return int64(d) }
