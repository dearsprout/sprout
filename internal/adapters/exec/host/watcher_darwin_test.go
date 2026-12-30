package host

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

func TestWatcherSeatbelt(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Instance: root, StateDir: filepath.Join(root, "work/process"), UserHome: root, AssistantHome: filepath.Join(root, "assistant"), Supervisor: filepath.Join(root, "program/sprout")}
	if b, e := exec.Command("go", "build", "-o", cfg.Supervisor, "../../../../cmd/sprout").CombinedOutput(); e != nil {
		t.Fatal(e, string(b))
	}
	m, err := Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	t.Setenv("SPROUT_SECRET_TEST", "synthetic")
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, path), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("private", "secret")
	write("assistant/input", "hello")
	if err := os.Symlink("input", filepath.Join(cfg.AssistantHome, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(".", filepath.Join(cfg.AssistantHome, "nest")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"../private", "link", "nest/input", "/etc/hosts", "input\x00"} {
		if _, err := m.ReadScript(path); err == nil {
			t.Fatal(path)
		}
	}
	for _, body := range []string{"bad\x00", "\xff", strings.Repeat("a", 65537)} {
		write("assistant/bad", body)
		if _, err := m.ReadScript("bad"); err == nil {
			t.Fatal("bad script accepted")
		}
	}
	run := func(ctx context.Context, script string, state []byte) (data.ScriptOutput, error) {
		w := data.Watcher{Script: script, Trigger: "script", SHA: fmt.Sprintf("%x", sha256.Sum256([]byte(script)))}
		w.Authorization = w.Binding()
		return m.RunScript(ctx, w, state)
	}
	script := fmt.Sprintf(`#!/bin/bash
set -e
test "$(cat input)" = hello
if cat .env.local; then exit 24; fi
if echo bad > "$WATCHER_STATE_DIR/id_rsa"; then exit 25; fi
test -z "$SPROUT_SECRET_TEST"
if echo bad > input; then exit 21; fi
if echo bad > %q; then exit 22; fi
if cat %q; then exit 23; fi
mkdir "$WATCHER_STATE_DIR/sub"
echo saved > "$WATCHER_STATE_DIR/sub/value"
echo '{"status":"silent"}'
`, root+"/outside", root+"/private")
	write("assistant/.env.local", "synthetic")
	write("assistant/check.sh", script)
	saved, err := m.ReadScript("check.sh")
	if err != nil {
		t.Fatal(err)
	}
	write("assistant/check.sh", "exit 1")
	out, err := run(t.Context(), saved, nil)
	if err != nil || strings.TrimSpace(string(out.Stdout)) != `{"status":"silent"}` {
		t.Fatalf("run %v %#v", err, out)
	}
	next, err := run(t.Context(), `cat "$WATCHER_STATE_DIR/sub/value"`, out.State)
	if err != nil || string(next.Stdout) != "saved\n" {
		t.Fatalf("copy %v %#v", err, next)
	}
	if _, err := run(t.Context(), `head -c 65537 /dev/urandom`, nil); err == nil || !strings.Contains(err.Error(), "64 KiB") {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "connected")
	}))
	defer srv.Close()
	network, err := run(t.Context(), "#!/bin/sh\n/usr/bin/curl -qfsS --max-time 3 "+srv.URL, nil)
	if err != nil || string(network.Stdout) != "connected" {
		t.Fatalf("network %v %s %s", err, network.Stdout, network.Stderr)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	result, err := run(ctx, "sleep 20 & echo $!; wait", nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout %v %#v", err, result)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(result.Stdout)))
	if err != nil || pid < 1 {
		t.Fatal("no child pid", err, result.Stderr)
	}
	for i := 0; i < 50 && syscall.Kill(pid, 0) == nil; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		t.Fatal("child still running")
	}
}
