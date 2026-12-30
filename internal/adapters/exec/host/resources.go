package host

import (
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
)

// ResourceLimits apply to the entire manager's process subtree, including
// detached descendants. Zero values select bounded defaults when CgroupRoot is
// configured.
type ResourceLimits struct {
	MemoryBytes     int64
	Processes       int64
	CPUQuotaMicros  int64
	CPUPeriodMicros int64
}

func (r ResourceLimits) defaults() (ResourceLimits, error) {
	if r.MemoryBytes == 0 {
		r.MemoryBytes = 512 << 20
	}
	if r.Processes == 0 {
		r.Processes = 64
	}
	if r.CPUQuotaMicros == 0 {
		r.CPUQuotaMicros = 100000
	}
	if r.CPUPeriodMicros == 0 {
		r.CPUPeriodMicros = 100000
	}
	if r.MemoryBytes < 16<<20 || r.MemoryBytes > 16<<30 || r.Processes < 8 || r.Processes > 4096 || r.CPUPeriodMicros < 1000 || r.CPUPeriodMicros > 1000000 || r.CPUQuotaMicros < 1000 || r.CPUQuotaMicros > 8*r.CPUPeriodMicros {
		return r, execcontract.ErrInvalid
	}
	return r, nil
}
