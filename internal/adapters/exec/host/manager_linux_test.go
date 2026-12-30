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
	"testing"
	"time"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
)

func testManager(t *testing.T) (*Manager, Config, hostport.Owner) {
	t.Helper()
	b := os.Getenv("SPROUT_TEST_BWRAP")
	if b == "" {
		t.Skip("set SPROUT_TEST_BWRAP to run real Linux isolation")
	}
	root := t.TempDir()
	cfg := Config{AssistantHome: filepath.Join(root, "files"), StateDir: filepath.Join(root, "state"), Bwrap: b, MaxDuration: 8 * time.Second}
	m, e := Open(t.Context(), cfg)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = m.Close() })
	return m, cfg, hostport.Owner{SessionID: "session", AgentID: "root-agent", ActionID: "effect"}
}
func intp(n int) *int       { return &n }
func strp(s string) *string { return &s }
func await(t *testing.T, m *Manager, o hostport.Owner, id string) execcontract.Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	m.mu.Lock()
	p, e := m.owned(o, id)
	m.mu.Unlock()
	if e != nil {
		t.Fatal(e)
	}
	select {
	case <-ctx.Done():
		t.Fatal("process did not finish")
	case <-p.done:
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.err != nil {
		t.Fatal(p.err)
	}
	return m.result(p)
}

func TestLinuxLiteralInputIsolationAndReplay(t *testing.T) {
	m, cfg, o := testManager(t)
	t.Setenv("SPROUT_TEST_HOST_SECRET", "must-not-reach-child")
	secret := filepath.Join(filepath.Dir(cfg.AssistantHome), "private-marker")
	if e := os.WriteFile(secret, []byte("private"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(secret, filepath.Join(cfg.AssistantHome, "escape")); e != nil {
		t.Fatal(e)
	}
	input := "$(touch must-not-exist)\nliteral no newline"
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "cat; test -z \"${SPROUT_TEST_HOST_SECRET:-}\"; test ! -e /etc/passwd; test ! -r escape; printf once >> effect", Stdin: &input, YieldMS: intp(2000)})
	if e != nil || r.Status != "completed" || r.Stdout != input || r.ExitCode == nil || *r.ExitCode != 0 {
		t.Fatalf("%+v %v", r, e)
	}
	if _, e = os.Stat(filepath.Join(cfg.AssistantHome, "must-not-exist")); !os.IsNotExist(e) {
		t.Fatal("stdin expanded")
	}
	req := hostport.Request{Command: "cat; test -z \"${SPROUT_TEST_HOST_SECRET:-}\"; test ! -e /etc/passwd; test ! -r escape; printf once >> effect", Stdin: &input, YieldMS: intp(2000)}
	if e = m.Close(); e != nil {
		t.Fatal(e)
	}
	m, e = Open(t.Context(), cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	r, e = m.Exec(t.Context(), o, req)
	if e != nil || r.Stdout != input {
		t.Fatal(r, e)
	}
	b, _ := os.ReadFile(filepath.Join(cfg.AssistantHome, "effect"))
	if string(b) != "once" {
		t.Fatal("exec was replayed")
	}
	req.Command = "printf changed"
	if _, e = m.Exec(t.Context(), o, req); !errors.Is(e, execcontract.ErrConflict) {
		t.Fatal(e)
	}
	if e = m.Clear(o, r.SessionID); e != nil {
		t.Fatal(e)
	}
	req.Command = "cat; test -z \"${SPROUT_TEST_HOST_SECRET:-}\"; test ! -e /etc/passwd; test ! -r escape; printf once >> effect"
	if _, e = m.Exec(t.Context(), o, req); !errors.Is(e, execcontract.ErrNotFound) {
		t.Fatal("cleared action restarted", e)
	}
}

func TestLinuxBackgroundInputLogsAndOutbox(t *testing.T) {
	m, cfg, o := testManager(t)
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "cat", Background: true})
	if e != nil || r.Status != "running" {
		t.Fatal(r, e)
	}
	if _, e = m.Write(t.Context(), hostport.Owner{SessionID: "session", AgentID: "child", ActionID: "x"}, r.SessionID, "w", "wrong", true); !errors.Is(e, execcontract.ErrNotFound) {
		t.Fatal(e)
	}
	if e = m.Clear(o, r.SessionID); !errors.Is(e, execcontract.ErrRunning) {
		t.Fatal(e)
	}
	w, e := m.Write(t.Context(), o, r.SessionID, "w1", "one\ntwo\n", false)
	if e != nil || w.BytesWritten != 8 {
		t.Fatal(w, e)
	}
	w, e = m.Write(t.Context(), o, r.SessionID, "w1", "one\ntwo\n", false)
	if e != nil || w.BytesWritten != 8 {
		t.Fatal(w, e)
	}
	if _, e = m.Write(t.Context(), o, r.SessionID, "w1", "different", false); !errors.Is(e, execcontract.ErrConflict) {
		t.Fatal(e)
	}
	p, e := m.Poll(t.Context(), o, r.SessionID, time.Second)
	if e != nil || p.Stdout != "one\ntwo\n" {
		t.Fatal(p, e)
	}
	p, e = m.Poll(t.Context(), o, r.SessionID, 0)
	if e != nil || p.Stdout != "" {
		t.Fatal(p, e)
	}
	for range 2 {
		l, e := m.Log(o, r.SessionID, 1, 1)
		if e != nil || len(l.Lines) != 1 || l.Lines[0] != "two" || l.NextOffset != 2 || l.TotalLines != 2 {
			t.Fatal(l, e)
		}
	}
	if _, e = m.Write(t.Context(), o, r.SessionID, "w2", "", true); e != nil {
		t.Fatal(e)
	}
	r = await(t, m, o, r.SessionID)
	if r.Stdout != "one\ntwo\n" {
		t.Fatal(r)
	}
	if _, e = m.Poll(t.Context(), o, r.SessionID, 0); !errors.Is(e, execcontract.ErrCompletionQueued) {
		t.Fatal(e)
	}
	if len(m.Completions(o)) != 1 || len(m.List(hostport.Owner{SessionID: "other", AgentID: "root-agent", ActionID: "effect"})) != 0 {
		t.Fatal("ownership/outbox")
	}
	if e = m.Close(); e != nil {
		t.Fatal(e)
	}
	m, e = Open(t.Context(), cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	if len(m.Completions(o)) != 1 {
		t.Fatal("completion lost after restart")
	}
	if e = m.Ack(o, r.SessionID); e != nil {
		t.Fatal(e)
	}
	if len(m.Completions(o)) != 0 {
		t.Fatal("ack failed")
	}
}

func TestLinuxKillDetachedDescendantsAndTimeout(t *testing.T) {
	m, cfg, o := testManager(t)
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "setsid /bin/sh -c 'sleep 1; echo escaped > survivor' & sleep 20", Background: true})
	if e != nil {
		t.Fatal(e)
	}
	// Give the detached child time to start; its write remains in the future.
	time.Sleep(100 * time.Millisecond)
	r, e = m.Kill(t.Context(), o, r.SessionID)
	if e != nil || r.Status != "failed" || r.FailureKind != "killed" {
		t.Fatal(r, e)
	}
	time.Sleep(1100 * time.Millisecond)
	if _, e = os.Stat(filepath.Join(cfg.AssistantHome, "survivor")); !os.IsNotExist(e) {
		t.Fatal("detached descendant survived")
	}
	m.cfg.MaxDuration = 100 * time.Millisecond
	o.ActionID = "timeout"
	r, e = m.Exec(t.Context(), o, hostport.Request{Command: "sleep 5", YieldMS: intp(2000)})
	if e != nil || r.FailureKind != "timeout" {
		t.Fatal(r, e)
	}
}

func TestLinuxRecoveryInputIntentAndStateLock(t *testing.T) {
	m, cfg, o := testManager(t)
	if other, e := Open(t.Context(), cfg); !errors.Is(e, execcontract.ErrBusy) {
		if other != nil {
			other.Close()
		}
		t.Fatal("second manager acquired state", e)
	}
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "cat", Background: true})
	if e != nil {
		t.Fatal(e)
	}
	m.mu.Lock()
	p := m.processes[r.SessionID]
	p.r.Writes["uncertain"] = inputReceipt{Hash: fingerprint(struct {
		Data     string
		EOF      bool
		Supplied bool
	}{"one", false, false})}
	if e = m.save(p); e != nil {
		t.Fatal(e)
	}
	m.mu.Unlock()
	if _, e = m.Write(t.Context(), o, r.SessionID, "uncertain", "one", false); !errors.Is(e, execcontract.ErrOutcomeUnknown) {
		t.Fatal(e)
	}
	if e = m.Close(); e != nil {
		t.Fatal(e)
	}
	file := filepath.Join(cfg.StateDir, r.SessionID+".json")
	b, e := os.ReadFile(file)
	if e != nil {
		t.Fatal(e)
	}
	var saved record
	if e = json.Unmarshal(b, &saved); e != nil {
		t.Fatal(e)
	}
	saved.Result.Status = "running"
	saved.Result.FailureKind = ""
	saved.Result.ExitCode = nil
	b, _ = json.Marshal(saved)
	if e = os.WriteFile(file, b, 0600); e != nil {
		t.Fatal(e)
	}
	m, e = Open(t.Context(), cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	list := m.List(o)
	if len(list) != 1 || list[0].Status != "failed" || list[0].FailureKind != "outcome_unknown" {
		t.Fatal(list)
	}
	if len(m.Completions(o)) != 1 {
		t.Fatal("recovered result not queued")
	}
}

func TestLinuxOutputBoundAndBinaryRestart(t *testing.T) {
	m, cfg, o := testManager(t)
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "printf '\\377hello\\n'", YieldMS: intp(2000)})
	if e != nil || r.Stdout != "�hello\n" {
		t.Fatal(r, e)
	}
	if e = m.Close(); e != nil {
		t.Fatal(e)
	}
	m, e = Open(t.Context(), cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	p, e := m.Poll(t.Context(), o, r.SessionID, 0)
	if e != nil || p.Stdout != "�hello\n" {
		t.Fatal(p, e)
	}
	o.ActionID = "limit"
	r, e = m.Exec(t.Context(), o, hostport.Request{Command: "yes output", YieldMS: intp(2000)})
	if e != nil || !r.Truncated || r.FailureKind != "output_limit" || len(r.Stdout) > outputLimit {
		t.Fatal("output not bounded", e, r.Status, r.FailureKind, len(r.Stdout))
	}
}

func TestLinuxNetworkAndPrivatePaths(t *testing.T) {
	m, _, o := testManager(t)
	r, e := m.Exec(t.Context(), o, hostport.Request{Command: "test ! -e /etc/shadow && test ! -e /run/docker.sock && test ! -e /Users && test ! -e /proc/1/root/etc/passwd; cat /proc/net/route", YieldMS: intp(2000)})
	if e != nil || r.Status != "completed" || *r.ExitCode != 0 || strings.Count(r.Stdout, "\n") != 1 {
		t.Fatal(r, e)
	}
	if _, e = m.Exec(t.Context(), hostport.Owner{SessionID: "session", AgentID: "a", ActionID: "bad-cwd"}, hostport.Request{Command: "true", Cwd: "/etc"}); !errors.Is(e, execcontract.ErrInvalid) {
		t.Fatal(e)
	}
}

func TestAssistantHomeMountPermissions(t *testing.T) {
	root := t.TempDir()
	cfg := Config{UserHome: root, Instance: filepath.Join(root, "instance"), StateDir: filepath.Join(root, "instance/state")}
	for _, home := range []string{"shared/assistant", "instance/homes/assistant"} {
		cfg.AssistantHome = filepath.Join(root, home)
		for _, raw := range []string{"cat browser/shot", "ls memory", "date", "touch USER.md", "mkdir memory/sub", "mv memory/a memory/b"} {
			command, err := execcontract.ParseCommand(raw)
			if err != nil {
				t.Fatal(err)
			}
			req := hostport.Request{Cwd: cfg.AssistantHome, Prepared: &command}
			args := sandboxArgs(cfg, req)
			want := "--ro-bind"
			switch command.Name {
			case "touch", "mkdir":
				want = "--bind"
			case "":
				want = "--bind"
				args, err = linuxShell(cfg, req)
				if err != nil {
					t.Fatal(err)
				}
			}
			mounts := strings.Join(args, " ")
			bind := want + " " + cfg.AssistantHome + " " + cfg.AssistantHome
			if strings.Count(mounts, bind) != 1 || strings.Contains(mounts, cfg.AssistantHome+"/") {
				t.Fatalf("%s: %s", raw, mounts)
			}
			if (!command.Automatic() || inside(cfg.Instance, cfg.AssistantHome)) && !strings.Contains(mounts, "--tmpfs "+cfg.Instance+" "+bind+" --remount-ro "+cfg.Instance) {
				t.Fatal("instance mask", mounts)
			}
		}
	}
}

func TestLinuxAssistantHomeIsolation(t *testing.T) {
	bwrap := os.Getenv("SPROUT_TEST_BWRAP")
	if bwrap == "" {
		t.Skip("set SPROUT_TEST_BWRAP to run real Linux isolation")
	}
	root := t.TempDir()
	cfg := Config{Instance: filepath.Join(root, "state"), StateDir: filepath.Join(root, "state", "process"),
		UserHome: root, AssistantHome: filepath.Join(root, "shared", "assistant"), TmpBytes: 1 << 20}
	for _, name := range []string{"state/data", "shared/assistant/MEMORY.md", "shared/assistant/memory/day",
		"shared/assistant/workspace/example", "shared/assistant/browser/shot", "shared/assistant/apps/site",
		"shared/assistant/transcripts/log", "shared/assistant/.sprout-new-test"} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("marker"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Run a shell under each mount policy to verify kernel enforcement
	// independently of the whitelist's fixed argv.
	for _, raw := range []string{"cat browser/shot", "mkdir memory/dir", "touch USER.md", "mv memory/day memory/renamed"} {
		c, err := execcontract.ParseCommand(raw)
		if err != nil {
			t.Fatal(err)
		}
		req := hostport.Request{Cwd: cfg.AssistantHome, Prepared: &c, Command: `
			set -e
			pwd
			echo "$HOME"
			test "$(cat MEMORY.md memory/day workspace/example)" = markermarkermarker
			test "$(cat browser/shot apps/site transcripts/log .sprout-new-test)" = markermarkermarkermarker
			if cat ../../state/data 2>/dev/null; then exit 61; fi
		`}
		var args []string
		switch c.Name {
		case "":
			args, err = linuxShell(cfg, req)
			if err != nil {
				t.Fatal(err)
			}
			args = append(args, "--", "/bin/bash", "--noprofile", "--norc", "-c", req.Command+`
				printf edited > MEMORY.md
				printf note > memory/day
				mv memory/day memory/renamed
				test "$(cat MEMORY.md memory/renamed)" = editednote
				if touch ../../state/data 2>/dev/null; then exit 62; fi
			`)
		case "mkdir", "touch":
			req.Command += raw
			args = sandboxArgs(cfg, req)
		default:
			req.Command += `
				for path in MEMORY.md memory/day workspace/example browser/shot apps/site transcripts/log .sprout-new-test; do
					if touch "$path" 2>/dev/null; then exit 63; fi
				done
			`
			args = sandboxArgs(cfg, req)
		}
		if c.Automatic() {
			// This independent mount probe needs a shell and three test utilities.
			// Production mounts only the exact programs selected by literalPlan.
			args = append([]string{"--ro-bind", "/bin/sh", "/bin/sh", "--ro-bind", "/usr/bin/cat", "/usr/bin/cat", "--ro-bind", "/usr/bin/touch", "/usr/bin/touch", "--ro-bind", "/usr/bin/mkdir", "/usr/bin/mkdir"}, args...)
		}
		cmd := exec.CommandContext(t.Context(), bwrap, args...)
		cmd.Dir, cmd.Env = "/", []string{"LANG=C.UTF-8"}
		if out, err := cmd.CombinedOutput(); err != nil || string(out) != cfg.AssistantHome+"\n"+root+"\n" {
			t.Fatalf("%q: %v %s", raw, err, out)
		}
	}
}
