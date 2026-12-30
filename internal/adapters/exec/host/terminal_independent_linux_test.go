//go:build linux

package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
)

func tiManager(t *testing.T, limits ResourceLimits) (*Manager, Config, hostport.Owner) {
	t.Helper()
	if os.Getenv("SPROUT_TEST_CGROUP") == "" || os.Getenv("SPROUT_TEST_BWRAP") == "" {
		t.Skip("requires delegated Linux cgroup and bwrap")
	}
	d := t.TempDir()
	c := Config{AssistantHome: filepath.Join(d, "public"), StateDir: filepath.Join(d, "private"), Bwrap: os.Getenv("SPROUT_TEST_BWRAP"), InstanceID: "0123456789abcdef0123456789abcdef", CgroupRoot: os.Getenv("SPROUT_TEST_CGROUP"), Limits: limits, MaxDuration: 8 * time.Second, TmpBytes: 1 << 20}
	m, e := Open(t.Context(), c)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := m.Close(); e != nil {
			t.Error(e)
		}
	})
	return m, c, hostport.Owner{SessionID: "terminal-independent", AgentID: "agent", ActionID: "exec"}
}
func tiReady(t *testing.T, m *Manager, o hostport.Owner, id, marker string) {
	t.Helper()
	until := time.Now().Add(4 * time.Second)
	for time.Now().Before(until) {
		l, e := m.Log(o, id, 0, 1000)
		if e != nil {
			t.Fatal(e)
		}
		if strings.Contains(strings.Join(l.Lines, "\n"), marker) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("missing readiness", marker)
}
func tiCopyProbe(t *testing.T, c Config) {
	t.Helper()
	p, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(p)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(c.AssistantHome, "probe"), b, 0700); e != nil {
		t.Fatal(e)
	}
}
func tiAbsent(t *testing.T, p string) {
	t.Helper()
	if _, e := os.Stat(p); !os.IsNotExist(e) {
		t.Fatalf("path remains %s: %v", p, e)
	}
}

func TestTerminalIndependentInputReplayAndDrain(t *testing.T) {
	m, c, o := tiManager(t, ResourceLimits{})
	req := hostport.Request{Command: "stty -echo; printf 'READY\\n'; IFS= read -r line; printf 'VALUE=%s\\n' \"$line\"; printf once >> effect; i=0; while test $i -lt 512; do printf '尾声-%04d\\n' \"$i\"; i=$((i+1)); done; printf 'FINAL\\n' >&2", PTY: true, Background: true}
	r, e := m.Exec(t.Context(), o, req)
	if e != nil {
		t.Fatal(e)
	}
	tiReady(t, m, o, r.SessionID, "READY")
	for range 2 {
		if _, e = m.Exec(t.Context(), o, req); e != nil {
			t.Fatal(e)
		}
		if _, e = m.Write(t.Context(), o, r.SessionID, "literal", "$(touch injected)\\raw", false); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = m.Write(t.Context(), o, r.SessionID, "literal", "different", false); !errors.Is(e, execcontract.ErrConflict) {
		t.Fatal(e)
	}
	if _, e = m.SendKeys(t.Context(), o, r.SessionID, "invalid", []string{"enter", "unsupported"}, false); !errors.Is(e, execcontract.ErrInvalid) {
		t.Fatal(e)
	}
	if _, e = m.Write(t.Context(), o, r.SessionID, "eof", "discard-me", true); !errors.Is(e, execcontract.ErrInvalid) {
		t.Fatal(e)
	}
	for range 2 {
		if _, e = m.SendKeys(t.Context(), o, r.SessionID, "enter", []string{"ENTER"}, false); e != nil {
			t.Fatal(e)
		}
	}
	r = await(t, m, o, r.SessionID)
	if r.Status != "completed" || !strings.Contains(r.Stdout, "VALUE=$(touch injected)\\raw\r\n") || !strings.HasSuffix(r.Stdout, "尾声-0511\r\nFINAL\r\n") || strings.Count(r.Stdout, "尾声-") != 512 || r.Stderr != "" {
		t.Fatalf("bad result %+v", r)
	}
	tiAbsent(t, filepath.Join(c.AssistantHome, "injected"))
	tiAbsent(t, filepath.Join(m.groups.path, r.SessionID))
	if e = m.Close(); e != nil {
		t.Fatal(e)
	}
	m, e = Open(t.Context(), c)
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	if _, e = m.Exec(t.Context(), o, req); e != nil {
		t.Fatal(e)
	}
	if _, e = m.Write(t.Context(), o, r.SessionID, "literal", "$(touch injected)\\raw", false); e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(filepath.Join(c.AssistantHome, "effect"))
	if e != nil || string(b) != "once" {
		t.Fatal(string(b), e)
	}
	if len(m.Completions(o)) != 1 {
		t.Fatal("lost completion")
	}
	if e = m.Ack(o, r.SessionID); e != nil {
		t.Fatal(e)
	}
	if e = m.Clear(o, r.SessionID); e != nil {
		t.Fatal(e)
	}
	if _, e = m.Exec(t.Context(), o, req); !errors.Is(e, execcontract.ErrNotFound) {
		t.Fatal(e)
	}
}

func TestTerminalIndependentControlCancelAndKill(t *testing.T) {
	m, _, o := tiManager(t, ResourceLimits{})
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "stty -echo; trap 'printf INTERRUPTED; exit 0' INT; printf READY; while :; do sleep 0.1; done", PTY: true, Background: true})
	if e != nil {
		t.Fatal(e)
	}
	tiReady(t, m, o, r.SessionID, "READY")
	if _, e = m.SendKeys(t.Context(), o, r.SessionID, "ctrl", []string{"C-C"}, false); e != nil {
		t.Fatal(e)
	}
	r = await(t, m, o, r.SessionID)
	if r.Status != "completed" || !strings.Contains(r.Stdout, "INTERRUPTED") {
		t.Fatal(r)
	}
	o.ActionID = "cancel"
	ctx, cancel := context.WithCancel(t.Context())
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	r, e = m.Exec(ctx, o, hostport.Request{Command: "stty -echo; printf READY; sleep 0.2; printf FINISHED", PTY: true})
	if !errors.Is(e, context.Canceled) || r.Status != "running" {
		t.Fatal(r, e)
	}
	r = await(t, m, o, r.SessionID)
	if r.Status != "completed" || !strings.HasSuffix(r.Stdout, "FINISHED") {
		t.Fatal(r)
	}
	o.ActionID = "kill"
	r, e = m.Exec(t.Context(), o, hostport.Request{Command: "stty -echo; printf READY; setsid sleep 6 & wait", PTY: true, Background: true})
	if e != nil {
		t.Fatal(e)
	}
	tiReady(t, m, o, r.SessionID, "READY")
	if _, e = m.Kill(t.Context(), o, r.SessionID); e != nil {
		t.Fatal(e)
	}
	r = await(t, m, o, r.SessionID)
	if r.Status != "failed" {
		t.Fatal(r)
	}
	tiAbsent(t, filepath.Join(m.groups.path, r.SessionID))
}

func TestTerminalIndependentCgroupBirthAndIsolation(t *testing.T) {
	m, c, o := tiManager(t, ResourceLimits{MemoryBytes: 64 << 20, Processes: 16, CPUQuotaMicros: 20000, CPUPeriodMicros: 100000})
	other, _, oo := tiManager(t, ResourceLimits{MemoryBytes: 96 << 20, Processes: 24, CPUQuotaMicros: 30000, CPUPeriodMicros: 100000})
	if m.groups.path == other.groups.path {
		t.Fatal("shared resource pool")
	}
	req := hostport.Request{Command: "printf READY; read x; printf '%s' \"$x\"", Background: true}
	r, e := m.Exec(t.Context(), o, req)
	if e != nil {
		t.Fatal(e)
	}
	s, e := other.Exec(t.Context(), oo, req)
	if e != nil {
		t.Fatal(e)
	}
	tiReady(t, m, o, r.SessionID, "READY")
	tiReady(t, other, oo, s.SessionID, "READY")
	m.mu.Lock()
	p := m.processes[r.SessionID]
	pid := p.cmd.Process.Pid
	birth := p.cmd.SysProcAttr.UseCgroupFD
	fd := p.cmd.SysProcAttr.CgroupFD
	m.mu.Unlock()
	if !birth || fd < 0 {
		t.Fatal("launch omitted clone3 cgroup fd")
	}
	membership, e := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid))
	if e != nil || !strings.Contains(string(membership), m.groups.path+"/"+r.SessionID) { // host proc reports path relative to /sys/fs/cgroup
		if e != nil || !strings.Contains(string(membership), strings.TrimPrefix(m.groups.path, "/sys/fs/cgroup")+"/"+r.SessionID) {
			t.Fatal(string(membership), e)
		}
	}
	for name, want := range map[string]string{"memory.max": "67108864", "memory.swap.max": "0", "pids.max": "16", "cpu.max": "20000 100000"} {
		b, e := os.ReadFile(filepath.Join(m.groups.path, r.SessionID, name))
		if e != nil || strings.TrimSpace(string(b)) != want {
			t.Fatal(name, string(b), e)
		}
	}
	pool := m.groups.path
	if e = m.Close(); e != nil {
		t.Fatal(e)
	}
	tiAbsent(t, pool)
	if _, e = other.Write(t.Context(), oo, s.SessionID, "go", "survived\n", true); e != nil {
		t.Fatal(e)
	}
	s = await(t, other, oo, s.SessionID)
	if s.Status != "completed" || s.Stdout != "READYsurvived" {
		t.Fatal(s)
	}
	reopened, e := Open(t.Context(), c)
	if e != nil {
		t.Fatal(e)
	}
	defer reopened.Close()
	if len(reopened.Completions(o)) != 1 {
		t.Fatal("close receipt lost")
	}
	t.Log("clone3 UseCgroupFD enabled; live launcher in owned leaf; instance close leaves other instance functional")
}

func TestTerminalIndependentResourceEnforcement(t *testing.T) {
	m, c, o := tiManager(t, ResourceLimits{MemoryBytes: 48 << 20, Processes: 16, CPUQuotaMicros: 10000, CPUPeriodMicros: 100000})
	tiCopyProbe(t, c)
	for _, mode := range []string{"cpu", "pids", "memory"} {
		t.Run(mode, func(t *testing.T) {
			o.ActionID = mode
			r, e := m.Exec(t.Context(), o, hostport.Request{Command: "./probe -test.run=^TestTerminalIndependentProbe$", Env: map[string]string{"TI_MODE": mode, "GOMAXPROCS": "1"}, YieldMS: intp(3000)})
			if e != nil {
				t.Fatal(e)
			}
			r = await(t, m, o, r.SessionID)
			if mode == "memory" {
				if r.Status != "failed" || r.FailureKind != "memory_limit" {
					t.Fatal(r)
				}
			} else if r.Status != "completed" || !strings.Contains(r.Stdout, "BOUNDED-"+mode) {
				t.Fatal(r)
			}
			tiAbsent(t, filepath.Join(m.groups.path, r.SessionID))
		})
	}
	b, e := os.ReadFile(filepath.Join(m.groups.path, "cpu.stat"))
	if e != nil {
		t.Fatal(e)
	}
	throttled := int64(0)
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == "nr_throttled" {
			throttled, _ = strconv.ParseInt(f[1], 10, 64)
		}
	}
	if throttled == 0 {
		t.Fatal("no measured throttling", string(b))
	}
	t.Log("cpu.stat", string(b))
}
func TestTerminalIndependentProbe(t *testing.T) {
	switch os.Getenv("TI_MODE") {
	case "cpu":
		end := time.Now().Add(400 * time.Millisecond)
		n := 0
		for time.Now().Before(end) {
			n++
		}
		runtime.KeepAlive(n)
		fmt.Println("BOUNDED-cpu")
	case "memory":
		b := make([]byte, 96<<20)
		for i := 0; i < len(b); i += 4096 {
			b[i] = 1
		}
		runtime.KeepAlive(b)
		t.Fatal("fixed allocation escaped bound")
	case "pids":
		var cs []*exec.Cmd
		defer func() {
			for _, c := range cs {
				c.Process.Kill()
				c.Wait()
			}
		}()
		for range 24 {
			c := exec.Command("/bin/sleep", "2")
			if e := c.Start(); e != nil {
				fmt.Println("BOUNDED-pids", len(cs))
				return
			}
			cs = append(cs, c)
		}
		t.Fatal("fixed child count escaped bound")
	default:
		t.Skip("bounded subprocess probe")
	}
}

func TestTerminalIndependentTmpAndRejectedEOF(t *testing.T) {
	m, _, o := tiManager(t, ResourceLimits{})
	for _, input := range []string{"", "literal"} {
		_, e := m.Exec(t.Context(), o, hostport.Request{Command: "printf forbidden", PTY: true, Stdin: &input})
		if !errors.Is(e, execcontract.ErrInvalid) {
			t.Fatal(e)
		}
	}
	if len(m.List(o)) != 0 {
		t.Fatal("invalid PTY literal input launched")
	}
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "dd if=/dev/zero of=/tmp/test bs=262144 count=2 2>/dev/null && printf FIT; dd if=/dev/zero of=/tmp/test bs=1048576 count=2 2>/dev/null; rc=$?; test $rc -ne 0 && printf BOUNDED; test $(stat -c %s /tmp/test) -le 1048576", YieldMS: intp(2000)})
	if e != nil || r.Status != "completed" || r.Stdout != "FITBOUNDED" {
		t.Fatal(r, e)
	}
	o.ActionID = "fresh-tmp"
	r, e = m.Exec(t.Context(), o, hostport.Request{Command: "test ! -e /tmp/test", YieldMS: intp(2000)})
	if e != nil || r.Status != "completed" {
		t.Fatal(r, e)
	}
}

func TestTerminalIndependentCrashHelper(t *testing.T) {
	d := os.Getenv("TI_CRASH_ROOT")
	if d == "" {
		t.Skip("abrupt exit helper")
	}
	c := Config{AssistantHome: filepath.Join(d, "public"), StateDir: filepath.Join(d, "private"), Bwrap: os.Getenv("SPROUT_TEST_BWRAP"), InstanceID: "0123456789abcdef0123456789abcdef", CgroupRoot: os.Getenv("SPROUT_TEST_CGROUP"), Limits: ResourceLimits{MemoryBytes: 64 << 20, Processes: 16}, MaxDuration: 5 * time.Second}
	m, e := Open(t.Context(), c)
	if e != nil {
		t.Fatal(e)
	}
	o := hostport.Owner{SessionID: "terminal-crash", AgentID: "agent", ActionID: "effect"}
	_, e = m.Exec(t.Context(), o, hostport.Request{Command: "stty -echo; printf once >> effect; setsid /bin/sh -c 'touch ready; sleep 1; touch survived' & wait", PTY: true, Background: true})
	if e != nil {
		t.Fatal(e)
	}
	until := time.Now().Add(2 * time.Second)
	for time.Now().Before(until) {
		if _, e = os.Stat(filepath.Join(c.AssistantHome, "ready")); e == nil {
			os.Exit(29)
		}
		time.Sleep(5 * time.Millisecond)
	}
	m.Close()
	t.Fatal("helper readiness timed out")
}
func TestTerminalIndependentCrashRecovery(t *testing.T) {
	if os.Getenv("SPROUT_TEST_CGROUP") == "" || os.Getenv("SPROUT_TEST_BWRAP") == "" {
		t.Skip("requires Linux resource host")
	}
	d := t.TempDir()
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	cmd := exec.Command(exe, "-test.run=^TestTerminalIndependentCrashHelper$", "-test.timeout=8s")
	cmd.Env = []string{"TI_CRASH_ROOT=" + d, "SPROUT_TEST_BWRAP=" + os.Getenv("SPROUT_TEST_BWRAP"), "SPROUT_TEST_CGROUP=" + os.Getenv("SPROUT_TEST_CGROUP"), "TMPDIR=" + d}
	b, e := cmd.CombinedOutput()
	var ee *exec.ExitError
	if !errors.As(e, &ee) || ee.ExitCode() != 29 {
		t.Fatal(string(b), e)
	}
	c := Config{AssistantHome: filepath.Join(d, "public"), StateDir: filepath.Join(d, "private"), Bwrap: os.Getenv("SPROUT_TEST_BWRAP"), InstanceID: "0123456789abcdef0123456789abcdef", CgroupRoot: os.Getenv("SPROUT_TEST_CGROUP"), Limits: ResourceLimits{MemoryBytes: 64 << 20, Processes: 16}, MaxDuration: 5 * time.Second}
	m, e := Open(t.Context(), c)
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	o := hostport.Owner{SessionID: "terminal-crash", AgentID: "agent", ActionID: "effect"}
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "stty -echo; printf once >> effect; setsid /bin/sh -c 'touch ready; sleep 1; touch survived' & wait", PTY: true, Background: true})
	if e != nil || r.Status != "failed" || r.FailureKind != "outcome_unknown" {
		t.Fatal(r, e)
	}
	tiAbsent(t, filepath.Join(m.groups.path, r.SessionID))
	time.Sleep(1100 * time.Millisecond)
	tiAbsent(t, filepath.Join(c.AssistantHome, "survived"))
	b, e = os.ReadFile(filepath.Join(c.AssistantHome, "effect"))
	if e != nil || string(b) != "once" {
		t.Fatal(string(b), e)
	}
	if len(m.Completions(o)) != 1 {
		t.Fatal("lost crash completion")
	}
	if e = m.Ack(o, r.SessionID); e != nil {
		t.Fatal(e)
	}
	pool := m.groups.path
	if e = m.Close(); e != nil {
		t.Fatal(e)
	}
	tiAbsent(t, pool)
	m, e = Open(t.Context(), c)
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	if len(m.Completions(o)) != 0 {
		t.Fatal("crash completion ack not persistent")
	}
	t.Log("actual host exit 29; detached child absent; owned stale leaf cleaned; unknown receipt and ack persisted")
}
