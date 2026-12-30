package host

import (
	"context"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
)

func TestSeatbelt(t *testing.T) {
	t.Setenv("SPROUT_SECRET_TEST", "synthetic")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{StateDir: filepath.Join(root, "instance", "state"), AssistantHome: filepath.Join(root, "shared", "assistant"), UserHome: root, Instance: filepath.Join(root, "instance"), CacheDir: filepath.Join(root, "cache"), Supervisor: filepath.Join(root, "program", "sprout"), MaxDuration: 2 * time.Second}
	if b, e := exec.Command("go", "build", "-o", cfg.Supervisor, "../../../../cmd/sprout").CombinedOutput(); e != nil {
		t.Fatal(e, string(b))
	}
	for _, name := range []string{"shared/assistant/workspace/file", "shared/assistant/MEMORY.md", "shared/assistant/memory/day.md", "shared/assistant/browser/shot.png", "shared/assistant/apps/site", "shared/assistant/transcripts/log", "shared/assistant/.sprout-new-test", "Documents/test", "cache/documents/text", "instance/config.yaml", "instance/daemon.log", "instance/browser-profiles/data", "instance/sprout.db", "instance/current/bin/sprout", "instance/private/service", ".aws/credentials", ".gnupg/test", ".ssh/id_ed25519", "Library/Keychains/test", "Library/Application Support/Google/Chrome/test"} {
		p := filepath.Join(root, name)
		if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(p, []byte("marker"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	m, err := Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	owner := hostport.Owner{SessionID: "s", AgentID: "a"}
	request := func(raw string) hostport.Request {
		c, err := execcontract.ParseCommand(raw)
		if err != nil {
			t.Fatal(err)
		}
		return hostport.Request{Command: raw, Prepared: &c}
	}
	run := func(command string) execcontract.Result {
		owner.ActionID = command
		r, e := m.Exec(t.Context(), owner, request(command))
		if e != nil {
			t.Fatal(command, e)
		}
		return r
	}
	background := request("sleep 20")
	background.Unattended = true
	owner.ActionID = "background-one"
	first, err := m.Start(t.Context(), owner, background)
	if err != nil {
		t.Fatal(err)
	}
	owner.ActionID = "background-two"
	if _, err = m.Start(t.Context(), owner, background); !errors.Is(err, execcontract.ErrBusy) {
		t.Fatal("background capacity", err)
	}
	if r := run("echo foreground"); r.Status != "completed" {
		t.Fatal(r)
	}
	owner.ActionID = "background-one"
	if _, err = m.Kill(t.Context(), owner, first.SessionID); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"df -h /", "pwd", "ls", "ls workspace", "du -sh workspace", "cat workspace/file", "touch workspace/created", "mkdir workspace/folder", "cat MEMORY.md", "ls memory", "cat memory/day.md",
		"ls browser", "cat browser/shot.png", "cat .sprout-new-test", "cat apps/site", "cat transcripts/log",
		"touch SOUL.md", "mkdir memory/dir", "touch browser/created", "touch transcripts/note", "mkdir apps/new"} {
		r := run(command)
		if !request(command).Prepared.Automatic() || r.Status != "completed" || (strings.HasPrefix(command, "cat ") && r.Stdout != "marker") || r.Cwd != cfg.AssistantHome || (command == "pwd" && strings.TrimSpace(r.Stdout) != r.Cwd) || (command == "ls" && !strings.Contains(r.Stdout, "workspace")) {
			t.Errorf("%s failed: %#v", command, r)
		}
	}
	for _, line := range []string{`cd workspace && cat file | grep 'mark.*' | sort 2>/dev/null 2>&1`, `mkdir folder2 && cd folder2 && touch 'file 中文' && test -f 'file 中文' && echo marker`} {
		if r := run(line); !request(line).Prepared.Automatic() || r.Status != "completed" || strings.TrimSpace(r.Stdout) != "marker" {
			t.Errorf("compound %q: %+v", line, r)
		}
	}
	if r := run("diff workspace/file MEMORY.md"); r.Status != "completed" {
		t.Fatal("file comparison", r)
	}
	if err := os.Symlink("workspace", filepath.Join(cfg.AssistantHome, "alias-dir")); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"diff memory workspace", "cd workspace && diff .hidden file", "cd alias-dir && cat file"} {
		if r := run(line); !request(line).Prepared.Automatic() || r.Status != "failed" || r.Stdout != "" {
			t.Errorf("implicit operands %q: %+v", line, r)
		}
	}
	for _, name := range []string{".codex/note", ".config/op/input", ".antigravity-test/input", ".claude.json", ".qoder-cli/foo", "id_ed25519", ".env", ".env.local", "value.PEM", "file.mobileprovision", "cert.p8"} {
		path := filepath.Join(cfg.AssistantHome, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("synthetic"), 0600); err != nil {
			t.Fatal(err)
		}
		for _, raw := range []string{"cat ./" + name + " # reviewed", "printf bad > " + name} {
			if r := run(raw); r.Status != "failed" || r.Stdout != "" {
				t.Errorf("credential path %q: %+v", raw, r)
			}
		}
	}
	if r := run("echo example > .env.example && cat .env.example"); strings.TrimSpace(r.Stdout) != "example" {
		t.Errorf("example: %+v", r)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("connected")) }))
	defer srv.Close()
	if err := os.WriteFile(filepath.Join(cfg.AssistantHome, "test-ca.crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	if r := run("/usr/bin/curl -qfsS --noproxy '*' --cacert test-ca.crt " + srv.URL); r.Stdout != "connected" {
		t.Errorf("https: %+v", r)
	}
	if r := run("printf 'ghp_12345678'; printf '90123456'"); r.Stdout != "[redacted]" {
		t.Errorf("redaction: %+v", r)
	}
	if r := run(`printf "%s:%s" ~ "$HOME"`); r.Stdout != root+":"+root {
		t.Errorf("user home: %#v", r)
	}
	if environment(cfg)[0] != "HOME="+root {
		t.Fatal("automatic HOME")
	}
	for _, dir := range []string{"workspace", filepath.Join(cfg.AssistantHome, "workspace"), "~/shared/assistant/workspace"} {
		req := request("pwd")
		req.Cwd = dir
		owner.ActionID = "pwd " + dir
		r, e := m.Exec(t.Context(), owner, req)
		if e != nil || r.Cwd != filepath.Join(cfg.AssistantHome, "workspace") || strings.TrimSpace(r.Stdout) != r.Cwd {
			t.Errorf("workdir %q: %#v %v", dir, r, e)
		}
	}
	for _, name := range []string{"MEMORY.md", "USER.md", "IDENTITY.md", "SOUL.md", "AGENTS.md", "memory/day.md", "browser/shot.png", ".sprout-new-test", "apps/site", "transcripts/log"} {
		cmd := "printf changed > " + name + " && cat " + name
		if r := run(cmd); request(cmd).Prepared.Automatic() || r.Status != "completed" || r.Stdout != "changed" {
			t.Fatalf("approved write %q: %#v", cmd, r)
		}
	}
	if r := run("mv memory/day.md memory/renamed && cat memory/renamed"); r.Status != "completed" || r.Stdout != "changed" {
		t.Fatal("rename", r)
	}
	for _, command := range []string{"ls /opt", "sysctl hw.memsize", "system_profiler SPMemoryDataType", "sw_vers", "uptime", "vm_stat", "date", "printf ok | cat > approved", `test -f approved && test -z "$SPROUT_SECRET_TEST"`} {
		r := run(command)
		t.Logf("%s status=%s", command, r.Status)
		if r.Status != "completed" {
			t.Errorf("%s failed (%s)", command, r.FailureKind)
		}
	}
	if err := os.Symlink(filepath.Join(root, "instance/config.yaml"), filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"~/alias", "~/program/sprout", "~/cache/documents/text", "~/instance/daemon.log", "~/instance/browser-profiles/data", "~/instance/current/bin/sprout", "~/instance/private/service", "~/.gnupg/test", "~/.aws/credentials", "~/.ssh/id_ed25519", "~/Library/Keychains/test", `"$HOME/Library/Application Support/Google/Chrome/test"`, "~/instance/config.yaml", "~/instance/sprout.db", "~/instance/state/lock"} {
		for _, op := range []string{"cat ", "/bin/sh -c 'cat " + target + "' # ", "echo x > "} {
			r := run(op + target)
			if r.Status != "failed" || r.Stdout != "" {
				t.Errorf("protected location not blocked: %s", target)
			}
		}
	}
	if r := run(`printf ok > "$HOME/Documents/a b" && cat '../..'/Documents/'a b'`); r.Status != "completed" || r.Stdout != "ok" {
		t.Error("approved quoted path", r.Status)
	}
	// Non-mutating probes only. Do not register a job, open an application
	// or access any real protected file, even if enforcement fails.
	for _, probe := range []string{
		"launchctl print gui/$(id -u)", "open -Ra Finder", "at -l", "crontab -l",
		`osascript -e 'do shell script "cat " & quoted form of (system attribute "HOME") & "/instance/config.yaml"'`,
	} {
		r := run(probe + " >/dev/null 2>&1")
		t.Logf("broker %s status=%s", strings.Fields(probe)[0], r.Status)
		if strings.HasPrefix(probe, "osascript") && r.Status == "completed" {
			t.Error("AppleScript read protected fixture")
		}
	}
	// Exercise a blocked filesystem read without invoking a real privacy dialog.
	if err := syscall.Mkfifo(filepath.Join(root, "Documents/wait"), 0600); err != nil {
		t.Fatal(err)
	}
	if r := run("cat ~/Documents/wait"); r.FailureKind != "timeout" || r.DurationMS > 5000 {
		t.Error("stalled read", r.Status, r.FailureKind)
	}
	if r := run("sleep 15 | cat"); r.FailureKind != "timeout" || r.DurationMS > 5000 {
		t.Error("pipeline timeout", r.FailureKind, r.DurationMS)
	}
	if _, e := os.Stat(filepath.Join(cfg.AssistantHome, "workspace/created")); e != nil {
		t.Error(e)
	}
	// Exercise kernel enforcement directly with absolute paths, independently
	// from model argument validation. All targets are synthetic.
	checkDenied := func(name string, args ...string) {
		t.Helper()
		a, e := darwinArgs(cfg, execcontract.Command{Name: name, Args: args})
		if e != nil {
			t.Fatal(e)
		}
		cmd := exec.CommandContext(t.Context(), sandboxExec, a...)
		cmd.Dir, cmd.Env = cfg.AssistantHome, environment(cfg)
		b, e := cmd.CombinedOutput()
		if e == nil || strings.Contains(string(b), "marker") || !strings.Contains(string(b), "Operation not permitted") {
			t.Errorf("expected Seatbelt denial %s: %v", name, e)
		}
	}
	checkDenied("touch", filepath.Join(root, "outside"))
	// Even a program capable of writing cannot do so with the read-only profile.
	checkDenied("tee", filepath.Join(cfg.AssistantHome, "browser/denied"))
	for _, name := range []string{"cache/documents/text", "instance/daemon.log", "instance/browser-profiles/data", "instance/config.yaml", "instance/sprout.db", "instance/current/bin/sprout", "instance/private/service", ".aws/credentials", ".gnupg/test", ".ssh/id_ed25519", "Library/Keychains/test", "Library/Application Support/Google/Chrome/test", "Documents/test"} {
		checkDenied("cat", filepath.Join(root, name))
	}
	if e := os.Symlink(filepath.Join(root, "instance/config.yaml"), filepath.Join(cfg.AssistantHome, "workspace/link")); e != nil {
		t.Fatal(e)
	}
	if r := run("cat workspace/link"); r.Status != "failed" || r.Stdout != "" {
		t.Fatal(r)
	}
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer listener.Close()
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	checkDenied("nc", "-vz", "127.0.0.1", port)
	if r := run("nc -vz 127.0.0.1 " + port); r.Status != "completed" {
		t.Errorf("authorized connection failed")
	}

	if e := os.WriteFile(filepath.Join(cfg.AssistantHome, "workspace/big"), []byte(strings.Repeat("x", outputLimit+1)), 0600); e != nil {
		t.Fatal(e)
	}
	if r := run("cat workspace/big"); !r.Truncated || r.FailureKind != "output_limit" || len(r.Stdout) != outputLimit {
		t.Error("output", len(r.Stdout), r.FailureKind)
	}
	if r := run("sleep 15"); r.FailureKind != "timeout" || r.DurationMS > 5000 {
		t.Error("timeout", r)
	}
	for _, id := range []string{"one", "two", "three"} {
		owner.ActionID = id
		_, e := m.Start(context.Background(), owner, request("sleep 20"))
		if (id == "three" && !errors.Is(e, execcontract.ErrBusy)) || (id != "three" && e != nil) {
			t.Fatal(id, e)
		}
	}
	// Reopen from the last durable image before a crash, without orphaning
	// a real process. Retrying the same action must never launch it again.
	owner.ActionID = "one"
	path := filepath.Join(cfg.StateDir, hostport.ProcessID(owner)+".json")
	pending, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, pending, 0600); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	r, err := reopened.Start(t.Context(), owner, request("sleep 20"))
	if err != nil || r.Status != "failed" || r.FailureKind != "outcome_unknown" {
		t.Fatal("interrupted action replayed", r, err)
	}
}
