//go:build linux

package host

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
)

func resourceManager(t *testing.T, limits ResourceLimits) (*Manager, Config, hostport.Owner) {
	t.Helper()
	cg, bwrap := os.Getenv("SPROUT_TEST_CGROUP"), os.Getenv("SPROUT_TEST_BWRAP")
	if cg == "" || bwrap == "" {
		t.Skip("set delegated SPROUT_TEST_CGROUP and SPROUT_TEST_BWRAP")
	}
	d := t.TempDir()
	cfg := Config{AssistantHome: filepath.Join(d, "work"), StateDir: filepath.Join(d, "private"), Bwrap: bwrap, InstanceID: "0123456789abcdef0123456789abcdef", CgroupRoot: cg, Limits: limits, MaxDuration: 10 * time.Second}
	m, e := Open(t.Context(), cfg)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := m.Close(); e != nil {
			t.Error(e)
		}
	})
	self, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(self)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(cfg.AssistantHome, "probe"), b, 0700); e != nil {
		t.Fatal(e)
	}
	return m, cfg, hostport.Owner{SessionID: "resources", AgentID: "agent", ActionID: "effect"}
}

func TestLinuxCgroupLimitsAndAccounting(t *testing.T) {
	m, _, o := resourceManager(t, ResourceLimits{MemoryBytes: 64 << 20, Processes: 16, CPUQuotaMicros: 10000, CPUPeriodMicros: 100000})
	for file, want := range map[string]string{"memory.max": "67108864", "memory.swap.max": "0", "pids.max": "16", "cpu.max": "10000 100000"} {
		b, e := m.groups.root.ReadFile(file)
		if e != nil || strings.TrimSpace(string(b)) != want {
			t.Fatal(file, string(b), e)
		}
	}
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "./probe -test.run=^TestResourceHelper$", Env: map[string]string{"SPROUT_RESOURCE_MODE": "cpu", "GOMAXPROCS": "1"}, YieldMS: intp(3000)})
	if e != nil || r.Status != "completed" {
		t.Fatal(r, e)
	}
	b, e := m.groups.root.ReadFile("cpu.stat")
	if e != nil {
		t.Fatal(e)
	}
	n := int64(0)
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == "nr_throttled" {
			n, _ = strconv.ParseInt(f[1], 10, 64)
		}
	}
	if n == 0 {
		t.Fatal("no actual CPU throttling", string(b))
	}
	entries, e := os.ReadDir(m.groups.path)
	if e != nil {
		t.Fatal(e)
	}
	for _, item := range entries {
		if item.IsDir() {
			t.Fatal("finished leaf not removed", item.Name())
		}
	}
}

func TestLinuxCgroupMemoryAndProcessLimits(t *testing.T) {
	m, _, o := resourceManager(t, ResourceLimits{MemoryBytes: 48 << 20, Processes: 12})
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "./probe -test.run=^TestResourceHelper$", Env: map[string]string{"SPROUT_RESOURCE_MODE": "memory", "GOMAXPROCS": "1"}, YieldMS: intp(3000)})
	if e != nil || r.Status != "failed" || r.FailureKind != "memory_limit" {
		t.Fatal(r, e)
	}
	o.ActionID = "pids"
	r, e = m.Exec(t.Context(), o, hostport.Request{Command: "./probe -test.run=^TestResourceHelper$", Env: map[string]string{"SPROUT_RESOURCE_MODE": "pids", "GOMAXPROCS": "1"}, YieldMS: intp(3000)})
	if e != nil || r.Status != "completed" || !strings.Contains(r.Stdout, "bounded process count") {
		t.Fatal(r, e)
	}
}

// This helper runs only inside the test's bounded cgroup and namespace. All
// loops have fixed bounds; there is no machine-wide exhaustion experiment.
func TestResourceHelper(t *testing.T) {
	switch os.Getenv("SPROUT_RESOURCE_MODE") {
	case "cpu":
		end := time.Now().Add(300 * time.Millisecond)
		n := uint64(0)
		for time.Now().Before(end) {
			n++
		}
		runtime.KeepAlive(n)
	case "memory":
		b := make([]byte, 128<<20)
		for i := 0; i < len(b); i += 4096 {
			b[i] = 1
		}
		runtime.KeepAlive(b)
		t.Fatal("memory limit did not stop fixed allocation")
	case "pids":
		var children []*exec.Cmd
		defer func() {
			for _, c := range children {
				_ = c.Process.Kill()
				_ = c.Wait()
			}
		}()
		for range 16 {
			c := exec.Command("/bin/sleep", "1")
			if e := c.Start(); e != nil {
				fmt.Println("bounded process count")
				return
			}
			children = append(children, c)
		}
		t.Fatal("fixed child count was not bounded")
	default:
		t.Skip("bounded subprocess helper")
	}
}
