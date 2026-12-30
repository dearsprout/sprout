//go:build darwin || linux

package host

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	fileexec "github.com/dearsprout/sprout/internal/adapters/exec/files"
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
	"github.com/dearsprout/sprout/internal/features/identity"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == SupervisorCommand {
		os.Exit(SupervisorMain(os.Args[2:]))
	}
	os.Exit(m.Run())
}

func TestAssistantHomeCannotExposeProtectedRoots(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{UserHome: root, Instance: filepath.Join(root, "instance"),
		StateDir: filepath.Join(root, "instance/state"), CacheDir: filepath.Join(root, "instance/cache")}
	for _, name := range []string{"instance/cache/assistant", "instance/state/assistant", ".ssh/assistant", "Library/Keychains/assistant", ".config/chromium/assistant", "."} {
		cfg.AssistantHome = filepath.Join(root, name)
		if _, err := Open(t.Context(), cfg); !errors.Is(err, execcontract.ErrInvalid) {
			t.Errorf("overlap with %s: %v", name, err)
		}
	}
}

func TestAssistantHomeBoundary(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "assistant")
	for _, dir := range []string{"workspace", "memory", "browser"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	src := filepath.Join(home, "memory/day")
	if err := os.WriteFile(src, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, alias := range []string{"browser/alias", "workspace/alias", "USER.md"} {
		if err := os.Link(src, filepath.Join(home, alias)); err != nil {
			t.Fatal(err)
		}
	}
	if err := workspaceBoundary(t.Context(), home); err != nil {
		t.Fatal("internal hardlinks", err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(home, link); err != nil {
		t.Fatal(err)
	}
	if err := workspaceBoundary(t.Context(), link); !errors.Is(err, execcontract.ErrInvalid) {
		t.Fatal("root symlink", err)
	}
	if err := syscall.Mkfifo(filepath.Join(home, "browser/pipe"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := workspaceBoundary(t.Context(), home); !errors.Is(err, execcontract.ErrInvalid) {
		t.Fatal("special file", err)
	}
}

// Exercise the real process host with the home below SPROUT_HOME. The
// exception for this bind must not expose the rest of the instance.
func TestCommandsInsideInstance(t *testing.T) {
	bwrap := os.Getenv("SPROUT_TEST_BWRAP")
	if runtime.GOOS == "linux" && bwrap == "" {
		t.Skip("set SPROUT_TEST_BWRAP to run real Linux isolation")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	instance := filepath.Join(root, "instance")
	home := filepath.Join(instance, "homes", "assistant")
	cfg := Config{AssistantHome: home, UserHome: root, Instance: instance, StateDir: filepath.Join(instance, "state"),
		Bwrap: bwrap, Supervisor: filepath.Join(root, "program", "sprout")}
	if out, err := exec.Command("go", "build", "-o", cfg.Supervisor, "../../../../cmd/sprout").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	for _, name := range []string{"config.yaml", "homes/sibling/data", "homes/assistant/USER.md", "homes/assistant/browser/shot"} {
		p := filepath.Join(instance, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("marker"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	files, err := fileexec.Open(home, filepath.Join(instance, "receipts"), identity.NewDocuments(home))
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	m, err := Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	run := func(raw, dir string, automatic bool) (execcontract.Result, error) {
		t.Helper()
		c, err := execcontract.ParseInvocation(raw, dir)
		if err != nil || c.Automatic() != automatic {
			t.Fatalf("unexpected review for %q in %q: %v", raw, dir, err)
		}
		owner := hostport.Owner{SessionID: "s", AgentID: "a", ActionID: raw + ":" + dir}
		return m.Exec(t.Context(), owner, hostport.Request{Command: raw, Cwd: dir, Prepared: &c})
	}
	for _, dir := range []string{"browser", "apps", "transcripts", "tmp", "~/instance/homes/assistant/memory"} {
		r, err := run("pwd", dir, true)
		if err != nil || r.Status != "completed" || r.Cwd != filepath.Join(home, filepath.Base(dir)) || strings.TrimSpace(r.Stdout) != r.Cwd {
			t.Fatalf("workdir %q: %#v %v", dir, r, err)
		}
	}
	for _, raw := range []string{"mkdir memory/sub", "touch memory/sub/day", "touch USER.md", "ls browser", "cat browser/shot"} {
		r, err := run(raw, "", true)
		if err != nil || r.Status != "completed" || raw == "cat browser/shot" && r.Stdout != "marker" {
			t.Fatalf("%q: %#v %v", raw, r, err)
		}
	}
	if text, err := files.ReadForModel(t.Context(), "s", "USER.md", 1, 10); err != nil || text != "marker" {
		t.Fatal("initial read", text, err)
	}
	r, err := run("printf note > memory/sub/day && mv memory/sub/day memory/day && printf edited > USER.md && cat memory/day browser/shot", "", false)
	if err != nil || r.Status != "completed" || r.Stdout != "notemarker" {
		t.Fatal("approved changes", r, err)
	}
	write := workspacefs.ModelFileRequest{SessionID: "s", OperationID: "stale", Path: "USER.md", Mode: "overwrite", Content: "stale"}
	if _, err := files.ModifyForModel(t.Context(), write); !errors.Is(err, workspacefs.ErrReadRequired) {
		t.Fatal("stale overwrite after shell edit", err)
	}
	if text, err := files.ReadForModel(t.Context(), "s", "USER.md", 1, 10); err != nil || text != "edited" {
		t.Fatal("reread", text, err)
	}
	if _, err := files.ReadForModel(t.Context(), "s", "browser/shot", 1, 10); !errors.Is(err, workspacefs.ErrForbidden) {
		t.Fatal("file tool exposed screenshot", err)
	}
	write.OperationID, write.Path = "journal", "memory/day"
	if _, err := files.ModifyForModel(t.Context(), write); !errors.Is(err, workspacefs.ErrForbidden) {
		t.Fatal("file tool allowed journal write", err)
	}
	protected := filepath.Join(instance, "config.yaml")
	if err := os.Symlink(protected, filepath.Join(home, "browser/link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("browser", filepath.Join(home, "alias")); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"alias", "..", "~/instance", "browser/../memory"} {
		if _, err := run("pwd", dir, true); !errors.Is(err, execcontract.ErrInvalid) {
			t.Fatal("accepted invalid cwd", dir, err)
		}
	}
	for _, raw := range []string{"cat browser/link", "touch browser/link", "cat browser/link && true", "echo x > browser/link",
		"cat ../../config.yaml", "echo x > ../../config.yaml", "cat ../sibling/data", "echo x > ../sibling/data",
		"ln ../../config.yaml memory/alias && cat memory/alias"} {
		r, err := run(raw, "", raw == "cat browser/link" || raw == "touch browser/link" || raw == "cat browser/link && true")
		if err != nil || r.Status != "failed" || r.Stdout != "" {
			t.Fatalf("instance access %q: %#v %v", raw, r, err)
		}
	}
	if err := os.Link(protected, filepath.Join(home, "memory/hardlink")); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"cat memory/hardlink", "echo x > memory/hardlink"} {
		r, err := run(raw, "", raw == "cat memory/hardlink")
		if !errors.Is(err, execcontract.ErrInvalid) || r.FailureKind != "launch_failed" {
			t.Fatal("outside hardlink", raw, r, err)
		}
	}
	if data, err := os.ReadFile(protected); err != nil || string(data) != "marker" {
		t.Fatal("instance data changed", err)
	}
}
