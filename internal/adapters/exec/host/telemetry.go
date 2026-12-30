package host

import (
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
)

import (
	"strconv"
	"strings"
)

// ResourceUsage reports unavailable kernel counters as null. Shared limits
// apply to the configured manager pool.

func copyUsage(in *execcontract.ResourceUsage) *execcontract.ResourceUsage {
	if in == nil {
		return nil
	}
	out := *in
	for _, slot := range []**int64{&out.CPUThrottledUsec, &out.CPUUsageUsec, &out.MemoryPeakBytes, &out.OOMKills, &out.SharedCPUMillis, &out.SharedMemoryLimitBytes} {
		if *slot != nil {
			n := **slot
			*slot = &n
		}
	}
	return &out
}

func counter(text, key string) *int64 {
	for _, line := range strings.Split(text, "\n") {
		parts := strings.Fields(line)
		if len(parts) != 2 || parts[0] != key {
			continue
		}
		return positiveNumber(parts[1])
	}
	return nil
}

func positiveNumber(text string) *int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
	if err != nil || n < 0 {
		return nil
	}
	return &n
}
