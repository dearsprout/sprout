package exec

// ResourceUsage reports unavailable kernel counters as null. Shared limits
// apply to the configured manager pool.
type ResourceUsage struct {
	CPUThrottledUsec       *int64 `json:"cpuThrottledUsec"`
	CPUUsageUsec           *int64 `json:"cpuUsageUsec"`
	MemoryPeakBytes        *int64 `json:"memoryPeakBytes"`
	OOMKills               *int64 `json:"oomKills"`
	SharedCPUMillis        *int64 `json:"sharedCpuMillis"`
	SharedMemoryLimitBytes *int64 `json:"sharedMemoryLimitBytes"`
}
