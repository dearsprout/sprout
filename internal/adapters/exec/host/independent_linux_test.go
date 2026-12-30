//go:build linux

package host

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
)

func independentManager(t *testing.T) (*Manager, Config, hostport.Owner) {
	t.Helper()
	b := os.Getenv("SPROUT_TEST_BWRAP")
	if b == "" {
		t.Skip("requires real Linux bwrap")
	}
	d := t.TempDir()
	c := Config{AssistantHome: filepath.Join(d, "workspace"), StateDir: filepath.Join(d, "private"), Bwrap: b, MaxDuration: 5 * time.Second}
	m, e := Open(t.Context(), c)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { m.Close() })
	return m, c, hostport.Owner{SessionID: "independent-session", AgentID: "agent-A", ActionID: "action-A"}
}
func independentFinished(t *testing.T, m *Manager, o hostport.Owner, id string) execcontract.Result {
	t.Helper()
	deadline := time.Now().Add(7 * time.Second)
	for time.Now().Before(deadline) {
		for _, r := range m.List(o) {
			if r.SessionID == id && r.Status != "running" {
				return r
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("process did not become terminal")
	return execcontract.Result{}
}
func TestIndependentHardlinkBoundary(t *testing.T) {
	m, c, o := independentManager(t)
	external := filepath.Join(filepath.Dir(c.AssistantHome), "outside-secret")
	if e := os.WriteFile(external, []byte("synthetic-private-value"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Link(external, filepath.Join(c.AssistantHome, "linked")); e != nil {
		t.Fatal(e)
	}
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "cat linked; printf tampered > linked", YieldMS: intp(2000)})
	if e != nil {
		return
	} // rejecting an unsafe workspace is an acceptable boundary
	b, e := os.ReadFile(external)
	if e != nil {
		t.Fatal(e)
	}
	if strings.Contains(r.Stdout, "synthetic-private-value") || string(b) != "synthetic-private-value" {
		t.Fatalf("outside file exposed and/or changed: stdout=%q outside=%q status=%s", r.Stdout, b, r.Status)
	}
}
func TestIndependentAgentAndReplayIsolation(t *testing.T) {
	m, c, o := independentManager(t)
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "cat >> effect", Background: true})
	if e != nil {
		t.Fatal(e)
	}
	other := o
	other.AgentID = "agent-B"
	if len(m.List(other)) != 0 || len(m.Completions(other)) != 0 {
		t.Fatal("cross-agent listing")
	}
	if _, e = m.Log(other, r.SessionID, 0, 10); !errors.Is(e, execcontract.ErrNotFound) {
		t.Fatal("cross-agent log", e)
	}
	if _, e = m.Poll(t.Context(), other, r.SessionID, 0); !errors.Is(e, execcontract.ErrNotFound) {
		t.Fatal("cross-agent poll", e)
	}
	if _, e = m.Kill(t.Context(), other, r.SessionID); !errors.Is(e, execcontract.ErrNotFound) {
		t.Fatal("cross-agent kill", e)
	}
	if _, e = m.Write(t.Context(), other, r.SessionID, "input", "wrong", true); !errors.Is(e, execcontract.ErrNotFound) {
		t.Fatal("cross-agent input", e)
	}
	if e = m.Ack(other, r.SessionID); !errors.Is(e, execcontract.ErrNotFound) {
		t.Fatal("cross-agent ack", e)
	}
	for range 2 {
		if _, e = m.Write(t.Context(), o, r.SessionID, "input", "once", true); e != nil {
			t.Fatal(e)
		}
	}
	independentFinished(t, m, o, r.SessionID)
	b, e := os.ReadFile(filepath.Join(c.AssistantHome, "effect"))
	if e != nil || string(b) != "once" {
		t.Fatal(string(b), e)
	}
	if e = m.Close(); e != nil {
		t.Fatal(e)
	}
	m, e = Open(t.Context(), c)
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	if _, e = m.Write(t.Context(), o, r.SessionID, "input", "once", true); e != nil {
		t.Fatal(e)
	}
	if _, e = m.Exec(t.Context(), o, hostport.Request{Command: "cat >> effect", Background: true}); e != nil {
		t.Fatal(e)
	}
	b, e = os.ReadFile(filepath.Join(c.AssistantHome, "effect"))
	if e != nil || string(b) != "once" {
		t.Fatal(string(b), e)
	}
}
func TestIndependentPollLogPersistence(t *testing.T) {
	m, c, o := independentManager(t)
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "printf 'first\\n'; read x; printf '%s\\n' \"$x\"; read x", Background: true})
	if e != nil {
		t.Fatal(e)
	}
	p, e := m.Poll(t.Context(), o, r.SessionID, time.Second)
	if e != nil || p.Stdout != "first\n" {
		t.Fatal(p, e)
	}
	p, e = m.Poll(t.Context(), o, r.SessionID, 0)
	if e != nil || p.Stdout != "" {
		t.Fatal(p, e)
	}
	if _, e = m.Write(t.Context(), o, r.SessionID, "w", "second\n", false); e != nil {
		t.Fatal(e)
	}
	p, e = m.Poll(t.Context(), o, r.SessionID, time.Second)
	if e != nil || p.Stdout != "second\n" {
		t.Fatal(p, e)
	}
	for range 2 {
		l, e := m.Log(o, r.SessionID, 0, 10)
		if e != nil || strings.Join(l.Lines, ",") != "first,second" {
			t.Fatal(l, e)
		}
	}
	if _, e = m.Write(t.Context(), o, r.SessionID, "end", "", true); e != nil {
		t.Fatal(e)
	}
	independentFinished(t, m, o, r.SessionID)
	if _, e = m.Poll(t.Context(), o, r.SessionID, 0); !errors.Is(e, execcontract.ErrCompletionQueued) {
		t.Fatal(e)
	}
	if len(m.Completions(o)) != 1 {
		t.Fatal("missing outbox")
	}
	if e = m.Ack(o, r.SessionID); e != nil {
		t.Fatal(e)
	}
	if e = m.Close(); e != nil {
		t.Fatal(e)
	}
	m, e = Open(t.Context(), c)
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	if len(m.Completions(o)) != 0 {
		t.Fatal("ack lost")
	}
	l, e := m.Log(o, r.SessionID, 1, 1)
	if e != nil || len(l.Lines) != 1 || l.Lines[0] != "second" {
		t.Fatal(l, e)
	}
	p, e = m.Poll(t.Context(), o, r.SessionID, 0)
	if e != nil || p.Stdout != "" {
		t.Fatal("poll cursor lost", p, e)
	}
}
func TestIndependentActualNamespaceAndCloseTree(t *testing.T) {
	m, c, o := independentManager(t)
	hostNS, e := os.Readlink("/proc/self/ns/net")
	if e != nil {
		t.Fatal(e)
	}
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "readlink /proc/self/ns/net; test ! -e /etc/passwd && test ! -e /run && test ! -e /proc/1/root/etc/passwd; cat /proc/net/route", YieldMS: intp(2000)})
	if e != nil || r.ExitCode == nil || *r.ExitCode != 0 || strings.Contains(r.Stdout, hostNS) || strings.Count(r.Stdout, "\n") != 2 {
		t.Fatal(r, e)
	}
	o.ActionID = "tree"
	r, e = m.Exec(t.Context(), o, hostport.Request{Command: "setsid /bin/sh -c 'touch ready; sleep 1; touch survived' & wait", Background: true})
	if e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if _, e = os.Stat(filepath.Join(c.AssistantHome, "ready")); e == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, e = os.Stat(filepath.Join(c.AssistantHome, "ready")); e != nil {
		t.Fatal("child never started", e)
	}
	if e = m.Close(); e != nil {
		t.Fatal(e)
	}
	time.Sleep(1100 * time.Millisecond)
	if _, e = os.Stat(filepath.Join(c.AssistantHome, "survived")); !os.IsNotExist(e) {
		t.Fatal("detached child survived manager close", e)
	}
}
func TestIndependentCancelledWaitAndTimeout(t *testing.T) {
	m, _, o := independentManager(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	r, e := m.Exec(ctx, o, hostport.Request{Command: "sleep 0.2; printf finished"})
	if !errors.Is(e, context.DeadlineExceeded) || r.Status != "running" {
		t.Fatal(r, e)
	}
	r = independentFinished(t, m, o, r.SessionID)
	if r.Status != "completed" {
		t.Fatal(r)
	}
	cs := m.Completions(o)
	if len(cs) != 1 || cs[0].Stdout != "finished" {
		t.Fatal(cs)
	}
	o.ActionID = "deadline"
	m.cfg.MaxDuration = 100 * time.Millisecond
	r, e = m.Exec(t.Context(), o, hostport.Request{Command: "sleep 2", YieldMS: intp(1000)})
	if e != nil || r.FailureKind != "timeout" {
		t.Fatal(r, e)
	}
}
func TestIndependentPrivateStateRejection(t *testing.T) {
	for _, kind := range []string{"symlink", "hardlink", "mode", "fifo"} {
		t.Run(kind, func(t *testing.T) {
			m, c, o := independentManager(t)
			r, e := m.Exec(t.Context(), o, hostport.Request{Command: "true", YieldMS: intp(1000)})
			if e != nil {
				t.Fatal(e)
			}
			if e = m.Close(); e != nil {
				t.Fatal(e)
			}
			p := filepath.Join(c.StateDir, r.SessionID+".json")
			switch kind {
			case "symlink":
				target := filepath.Join(filepath.Dir(c.StateDir), "record")
				if e = os.Rename(p, target); e != nil {
					t.Fatal(e)
				}
				if e = os.Symlink(target, p); e != nil {
					t.Fatal(e)
				}
			case "hardlink":
				if e = os.Link(p, filepath.Join(filepath.Dir(c.StateDir), "record")); e != nil {
					t.Fatal(e)
				}
			case "mode":
				if e = os.Chmod(p, 0644); e != nil {
					t.Fatal(e)
				}
			case "fifo":
				if e = os.Remove(p); e != nil {
					t.Fatal(e)
				}
				if e = syscall.Mkfifo(p, 0600); e != nil {
					t.Fatal(e)
				}
			}
			reopened, e := Open(t.Context(), c)
			if e == nil {
				reopened.Close()
				t.Fatal("unsafe state accepted")
			}
		})
	}
}
func TestIndependentSyntheticPendingRecovery(t *testing.T) {
	m, c, o := independentManager(t)
	req := hostport.Request{Command: "printf once >> effect", YieldMS: intp(1000)}
	r, e := m.Exec(t.Context(), o, req)
	if e != nil {
		t.Fatal(e)
	}
	if e = m.Close(); e != nil {
		t.Fatal(e)
	}
	p := filepath.Join(c.StateDir, r.SessionID+".json")
	b, e := os.ReadFile(p)
	if e != nil {
		t.Fatal(e)
	}
	var disk record
	if e = json.Unmarshal(b, &disk); e != nil {
		t.Fatal(e)
	}
	disk.Result.Status = "running"
	disk.Result.ExitCode = nil
	disk.Background = false
	b, e = json.Marshal(disk)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(p, b, 0600); e != nil {
		t.Fatal(e)
	}
	m, e = Open(t.Context(), c)
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	r, e = m.Exec(t.Context(), o, req)
	if e != nil || r.Status != "failed" || r.FailureKind != "outcome_unknown" {
		t.Fatal(r, e)
	}
	b, e = os.ReadFile(filepath.Join(c.AssistantHome, "effect"))
	if e != nil || string(b) != "once" {
		t.Fatal("pending exec replay", string(b), e)
	}
	if len(m.Completions(o)) != 1 {
		t.Fatal("foreground pending recovery lost completion")
	}
	t.Log("foreground interrupted recovery queued exactly once")
}

func TestIndependentLogTailUTF8(t *testing.T) {
	m, _, o := independentManager(t)
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "i=0; while test $i -lt 1400; do printf '中'; i=$((i+1)); done", YieldMS: intp(2000)})
	if e != nil || r.Status != "completed" {
		t.Fatal(r, e)
	}
	l, e := m.Log(o, r.SessionID, 0, 1)
	if e != nil {
		t.Fatal(e)
	}
	if !utf8.ValidString(l.Tail) {
		t.Fatalf("tail is invalid UTF-8: bytes=%d first=%x", len(l.Tail), []byte(l.Tail[:8]))
	}
}

func TestIndependentCrashHelper(t *testing.T) {
	d := os.Getenv("SPROUT_INDEPENDENT_CRASH_ROOT")
	if d == "" {
		t.Skip("subprocess helper")
	}
	cfg := Config{AssistantHome: filepath.Join(d, "workspace"), StateDir: filepath.Join(d, "private"), Bwrap: os.Getenv("SPROUT_TEST_BWRAP"), MaxDuration: 5 * time.Second}
	m, e := Open(t.Context(), cfg)
	if e != nil {
		t.Fatal(e)
	}
	o := hostport.Owner{SessionID: "crash-session", AgentID: "crash-agent", ActionID: "crash-action"}
	go func() {
		m.Exec(context.Background(), o, hostport.Request{Command: "touch ready; sleep 1; touch survived", YieldMS: intp(5000)})
	}()
	end := time.Now().Add(2 * time.Second)
	for time.Now().Before(end) {
		if _, e := os.Stat(filepath.Join(cfg.AssistantHome, "ready")); e == nil {
			os.Exit(23)
		}
		time.Sleep(10 * time.Millisecond)
	}
	m.Close()
	t.Fatal("crash child did not start")
}
func TestIndependentActualParentCrash(t *testing.T) {
	b := os.Getenv("SPROUT_TEST_BWRAP")
	if b == "" {
		t.Skip("requires real Linux bwrap")
	}
	d := t.TempDir()
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	cmd := exec.Command(exe, "-test.run=^TestIndependentCrashHelper$", "-test.timeout=8s")
	cmd.Env = []string{"SPROUT_TEST_BWRAP=" + b, "SPROUT_INDEPENDENT_CRASH_ROOT=" + d, "TMPDIR=" + d}
	output, e := cmd.CombinedOutput()
	var ee *exec.ExitError
	if !errors.As(e, &ee) || ee.ExitCode() != 23 {
		t.Fatal(string(output), e)
	}
	time.Sleep(1100 * time.Millisecond)
	if _, e = os.Stat(filepath.Join(d, "workspace", "survived")); !os.IsNotExist(e) {
		t.Fatal("child survived abrupt manager process exit", e)
	}
	c := Config{AssistantHome: filepath.Join(d, "workspace"), StateDir: filepath.Join(d, "private"), Bwrap: b}
	m, e := Open(t.Context(), c)
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	o := hostport.Owner{SessionID: "crash-session", AgentID: "crash-agent", ActionID: "crash-action"}
	rs := m.List(o)
	if len(rs) != 1 || rs[0].FailureKind != "outcome_unknown" || rs[0].Status != "failed" {
		t.Fatal(rs)
	}
	_, e = m.Exec(t.Context(), o, hostport.Request{Command: "touch ready; sleep 1; touch survived", YieldMS: intp(5000)})
	if e != nil {
		t.Fatal(e)
	}
	time.Sleep(1100 * time.Millisecond)
	if _, e = os.Stat(filepath.Join(d, "workspace", "survived")); !os.IsNotExist(e) {
		t.Fatal("interrupted exec replayed", e)
	}
	if len(m.Completions(o)) != 1 {
		t.Fatal("actual abrupt parent exit lost completion")
	}
	t.Log("actual abrupt parent exit recovered unknown and queued exactly once")
}
