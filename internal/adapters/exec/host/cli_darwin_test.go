package host

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
)

func TestCLISeatbeltGitHubUnauthenticated(t *testing.T) {
	gh, err := filepath.EvalSymlinks("/opt/homebrew/bin/gh")
	if err != nil {
		t.Skip("Homebrew gh not installed")
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"version"}, {"--help"}, {"auth", "status", "--hostname", "github.com", "--active"}} {
		var output bytes.Buffer
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		code, err := RunCLI(ctx, cc.CLIProcess{Program: gh, Home: home, Argv: args, Env: []string{"HOME=" + home, "GH_CONFIG_DIR=" + home + "/gh", "XDG_CONFIG_HOME=" + home + "/.config", "GH_NO_UPDATE_NOTIFIER=1", "GH_NO_EXTENSION_UPDATE_NOTIFIER=1", "GH_PROMPT_DISABLED=1", "PATH=/usr/bin:/bin"}, Stdout: &output, Stderr: &output})
		cancel()
		if err != nil || args[0] == "auth" && (code == 0 || !strings.Contains(output.String(), "not logged")) || args[0] != "auth" && (code != 0 || !strings.Contains(output.String(), "gh ")) {
			t.Fatalf("%v: %d %v %.300s", args, code, err, output.String())
		}
		t.Logf("%v: exit %d", args, code)
	}
	if _, err := os.Stat(home); err != nil {
		t.Fatal(err)
	}
}

func TestCLIPackagesReadOnlyFromHostShell(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{UserHome: base, Instance: filepath.Join(base, "instance"), StateDir: filepath.Join(base, "instance/state"), AssistantHome: filepath.Join(base, "assistant")}
	for _, dir := range []string{cfg.StateDir, cfg.AssistantHome, filepath.Join(cfg.Instance, "extensions/connectors/example")} {
		if err = os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	raw := "if echo test > " + cfg.Instance + "/extensions/connectors/example/manifest.yaml; then exit 6; fi; echo protected"
	args, err := darwinArgs(cfg, execcontract.Command{Raw: raw})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), sandboxExec, args...)
	cmd.Dir, cmd.Env = cfg.AssistantHome, shellEnvironment(cfg)
	b, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(b), "protected") {
		t.Fatal(err, string(b))
	}
}

func TestCLISeatbeltUserHome(t *testing.T) {
	real, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// -d checks the directory itself without enumerating any user files.
	for _, path := range []string{home, real, filepath.Join(real, ".config"), filepath.Join(real, "Library", "Keychains")} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		var output bytes.Buffer
		code, err := RunCLI(ctx, cc.CLIProcess{
			Program: "/bin/ls", Home: home, Env: []string{"HOME=" + home, "LANG=C"},
			Argv: []string{"-d", path}, Stdout: &output, Stderr: &output,
		})
		cancel()
		if err != nil || path == home && code != 0 || path != home && (code == 0 || !strings.Contains(output.String(), "Operation not permitted")) {
			t.Fatalf("directory boundary mismatch: %d %v %s", code, err, output.String())
		}
	}
}

// A local name goes through the same system resolver as any other, offline too.
func TestCLISeatbeltResolvesNames(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("reached")) }))
	defer server.Close()
	name, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	if found, err := net.LookupHost(name); err != nil || len(found) == 0 {
		t.Skip("host name does not resolve here")
	}
	var output bytes.Buffer
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	// Exit 6 means the name was not resolved. A refused connection is fine.
	code, err := RunCLI(ctx, cc.CLIProcess{Program: "/usr/bin/curl", Home: home, Env: []string{"HOME=" + home}, Argv: []string{"-sS", "-m", "5", "http://" + name + ":" + server.URL[strings.LastIndex(server.URL, ":")+1:]}, Stdout: &output, Stderr: &output})
	if err != nil || code == 6 {
		t.Fatalf("%d %v %s", code, err, output.String())
	}
}
