//go:build linux

package host

import (
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
)

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type resourcePool struct {
	path   string
	root   *os.Root
	limits ResourceLimits
}
type processGroup struct {
	path string
	root *os.Root
	fd   *os.File
}

func (p *resourcePool) budget() *execcontract.ResourceUsage {
	if p == nil {
		return nil
	}
	cpu, memory := p.limits.CPUQuotaMicros*1000/p.limits.CPUPeriodMicros, p.limits.MemoryBytes
	return &execcontract.ResourceUsage{SharedCPUMillis: &cpu, SharedMemoryLimitBytes: &memory}
}

// Read counters before removing the owned cgroup. Files are never reset; a
// missing/unsupported counter remains null. Linux cgroup v2 reports CPU in usec.
func (g *processGroup) usage(base *execcontract.ResourceUsage) *execcontract.ResourceUsage {
	result := copyUsage(base)
	if g == nil {
		return result
	}
	if result == nil {
		result = &execcontract.ResourceUsage{}
	}
	if data, err := g.root.ReadFile("cpu.stat"); err == nil {
		result.CPUUsageUsec = counter(string(data), "usage_usec")
		result.CPUThrottledUsec = counter(string(data), "throttled_usec")
	}
	if data, err := g.root.ReadFile("memory.peak"); err == nil {
		result.MemoryPeakBytes = positiveNumber(string(data))
	}
	if data, err := g.root.ReadFile("memory.events"); err == nil {
		result.OOMKills = counter(string(data), "oom_kill")
	}
	return result
}

// The configured parent is already delegated and has cpu/memory/pids enabled.
// We never move the service or reconfigure controllers in an existing parent.
func openResources(cfg Config, known map[string]*process) (*resourcePool, error) {
	if cfg.CgroupRoot == "" {
		return nil, nil
	}
	resolved, e := filepath.EvalSymlinks(cfg.CgroupRoot)
	if e != nil || !filepath.IsAbs(cfg.CgroupRoot) || resolved != filepath.Clean(cfg.CgroupRoot) {
		return nil, execcontract.ErrInvalid
	}
	var fs syscall.Statfs_t
	if e = syscall.Statfs(resolved, &fs); e != nil || uint64(fs.Type) != 0x63677270 {
		return nil, fmt.Errorf("%w: cgroup v2 required", execcontract.ErrUnavailable)
	}
	limits, e := cfg.Limits.defaults()
	if e != nil {
		return nil, e
	}
	if len(cfg.InstanceID) != 32 || strings.Trim(cfg.InstanceID, "0123456789abcdef") != "" {
		return nil, execcontract.ErrInvalid
	}
	name := "sprout-" + cfg.InstanceID
	base := filepath.Join(resolved, name)
	if e = os.Mkdir(base, 0700); e != nil && !os.IsExist(e) {
		return nil, e
	}
	r, e := os.OpenRoot(base)
	if e != nil {
		return nil, e
	}
	p := &resourcePool{path: base, root: r, limits: limits}
	f, e := r.Open(".")
	if e != nil {
		r.Close()
		return nil, e
	}
	entries, e := f.ReadDir(-1)
	f.Close()
	if e != nil {
		r.Close()
		return nil, e
	}
	// Do not kill an unexplained child merely because its name has our prefix.
	for _, entry := range entries {
		if entry.IsDir() {
			if _, ok := known[entry.Name()]; !ok {
				r.Close()
				return nil, fmt.Errorf("%w: unowned resource group", execcontract.ErrConflict)
			}
		}
	}
	for _, entry := range entries {
		if entry.IsDir() {
			g, e := p.open(entry.Name())
			if e != nil {
				r.Close()
				return nil, e
			}
			if e = g.close(); e != nil {
				r.Close()
				return nil, e
			}
		}
	}
	if e = configureLimits(r, limits); e == nil {
		e = controlWrite(r, "cgroup.subtree_control", "+cpu +memory +pids")
	}
	if e != nil {
		r.Close()
		_ = os.Remove(base)
		return nil, fmt.Errorf("%w: resource delegation unavailable", execcontract.ErrUnavailable)
	}
	return p, nil
}

func controlWrite(root *os.Root, name, value string) error {
	f, e := root.OpenFile(name, os.O_WRONLY|syscall.O_NOFOLLOW, 0)
	if e != nil {
		return e
	}
	_, e = f.WriteString(value)
	return errors.Join(e, f.Close())
}
func configureLimits(root *os.Root, r ResourceLimits) error {
	for _, item := range [][2]string{{"memory.max", strconv.FormatInt(r.MemoryBytes, 10)}, {"memory.swap.max", "0"}, {"memory.oom.group", "1"}, {"pids.max", strconv.FormatInt(r.Processes, 10)}, {"cpu.max", fmt.Sprintf("%d %d", r.CPUQuotaMicros, r.CPUPeriodMicros)}} {
		if e := controlWrite(root, item[0], item[1]); e != nil {
			return e
		}
	}
	return nil
}
func (p *resourcePool) open(id string) (*processGroup, error) {
	if len(id) != 64 || strings.ContainsAny(id, "/.") {
		return nil, execcontract.ErrInvalid
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return nil, execcontract.ErrInvalid
		}
	}
	path := filepath.Join(p.path, id)
	root, e := os.OpenRoot(path)
	if e != nil {
		return nil, e
	}
	fd, e := root.Open(".")
	if e != nil {
		root.Close()
		return nil, e
	}
	return &processGroup{path: path, root: root, fd: fd}, nil
}
func (p *resourcePool) create(id string) (*processGroup, error) {
	if p == nil {
		return nil, nil
	}
	if e := p.root.Mkdir(id, 0700); e != nil {
		return nil, e
	}
	g, e := p.open(id)
	if e != nil {
		_ = p.root.Remove(id)
		return nil, e
	}
	if e = configureLimits(g.root, p.limits); e != nil {
		_ = g.close()
		return nil, e
	}
	return g, nil
}
func (g *processGroup) kill() error {
	if g == nil {
		return nil
	}
	return controlWrite(g.root, "cgroup.kill", "1")
}
func (g *processGroup) oomKilled() bool {
	if g == nil {
		return false
	}
	b, e := g.root.ReadFile("memory.events")
	if e != nil {
		return false
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == "oom_kill" {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			return n > 0
		}
	}
	return false
}
func (g *processGroup) close() error {
	_, err := g.finish(nil)
	return err
}

// Freeze counters only after the entire owned subtree stopped, before its
// resource directory disappears. kill is asynchronous for descendants.
func (g *processGroup) finish(base *execcontract.ResourceUsage) (*execcontract.ResourceUsage, error) {
	if g == nil {
		return copyUsage(base), nil
	}
	err := g.kill()
	deadline := time.Now().Add(2 * time.Second)
	for {
		b, e := g.root.ReadFile("cgroup.events")
		if e != nil {
			err = errors.Join(err, e)
			break
		}
		if strings.Contains(string(b), "populated 0") {
			break
		}
		if time.Now().After(deadline) {
			err = errors.Join(err, fmt.Errorf("resource group remains populated"))
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	usage := g.usage(base)
	err = errors.Join(err, g.fd.Close(), g.root.Close())
	if err == nil {
		err = os.Remove(g.path)
	}
	return usage, err
}
func (p *resourcePool) close() error {
	if p == nil {
		return nil
	}
	return errors.Join(p.root.Close(), os.Remove(p.path))
}
