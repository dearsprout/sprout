//go:build !linux

package host

import (
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
)

type resourcePool struct{}
type processGroup struct{}

func openResources(cfg Config, _ map[string]*process) (*resourcePool, error) {
	if cfg.CgroupRoot != "" {
		return nil, execcontract.ErrUnavailable
	}
	return nil, nil
}
func (*resourcePool) create(string) (*processGroup, error) { return nil, nil }
func (*resourcePool) close() error                         { return nil }
func (*processGroup) kill() error                          { return nil }
func (*processGroup) close() error                         { return nil }
func (*processGroup) oomKilled() bool                      { return false }
func (*resourcePool) budget() *execcontract.ResourceUsage  { return nil }
func (*processGroup) usage(base *execcontract.ResourceUsage) *execcontract.ResourceUsage {
	return copyUsage(base)
}
func (*processGroup) finish(base *execcontract.ResourceUsage) (*execcontract.ResourceUsage, error) {
	return copyUsage(base), nil
}
