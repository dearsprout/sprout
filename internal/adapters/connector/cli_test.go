//go:build darwin || linux

package connector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dearsprout/sprout/extensions"
	"github.com/dearsprout/sprout/internal/adapters/connector/cli"
	hostexec "github.com/dearsprout/sprout/internal/adapters/exec/host"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

type cliTestStore struct {
	cc.DeviceStore
	revision string
	modes    map[string]string
}

func (*cliTestStore) HasIOSInstallation(context.Context) (bool, error) { return false, nil }

func (s *cliTestStore) LocalPermissions(context.Context, string) (string, map[string]string, error) {
	return s.revision, maps.Clone(s.modes), nil
}
func (s *cliTestStore) SaveLocalPermissions(_ context.Context, _ string, old, revision string, modes map[string]string) error {
	if old != s.revision {
		return cc.ErrPermissionConflict
	}
	s.revision, s.modes = revision, modes
	return nil
}

const testID = "demo_cli"
const testURL = "https://login.example.org/device"

func cliWrite(t *testing.T, file, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}
func cliFixture(t *testing.T, program, kind, url, delay string) (*Catalog, *cli.Runtime) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	assistant := filepath.Join(home, "work", "assistant")
	if err := os.MkdirAll(assistant, 0700); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "extensions", "connectors", testID)
	cliWrite(t, filepath.Join(dir, "connector.yaml"), "id: demo_cli\ntitle: 示例\ndescription: 测试连接器\nauth: {authorize: cli}\n")
	cliWrite(t, filepath.Join(dir, "CONNECTOR.md"), "一份完整的说明\n")
	fields := ""
	if kind != "secret" {
		fields = "    domains: [login.example.org]\n    url: '(https?://[^[:space:]]+)'\n"
	}
	if kind == "device_code" {
		fields += "    code: 'code: ([A-Z0-9-]+)'\n"
	}
	cliWrite(t, filepath.Join(dir, "manifest.yaml"), fmt.Sprintf(`version: 1
connector: demo_cli
cli: {binary: sample}
actions:
  read:
    default: allow
    label: 读取
    methods:
      sample.read: {label: 查看}
  write:
    default: ask
    label: 写入
    methods:
      sample.write: {label: 修改}
commands:
  pr: sample.write
  pr list: sample.read
  files: sample.read
  large: sample.read
  unsafe: sample.read
  token: sample.read
  overflow: sample.read
  nonzero: sample.read
  gone: sample.read
  fork: sample.write
sprout:
  login:
    type: %s
    argv: [login, %s, "%s", %s]
%s  status: [status]
  logout: [logout]
  deny: [login, logout, status]
  env:
    SAMPLE_CFG: ${HOME}/cfg
`, kind, kind, url, delay, fields))
	cliWrite(t, filepath.Join(home, "extensions", "connectors", "broken", "connector.yaml"), "invalid: [")
	base, _ := New()
	base, err = base.WithBuiltins(&cliTestStore{modes: map[string]string{}}, home, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	c, err := base.withCLI(t.Context(), []string{"broken", "github", testID}, extensions.Connectors, home, assistant, hostexec.RunCLI, func(name string) (string, error) {
		if name != "sample" {
			return "", errors.New("missing binary")
		}
		return program, nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := c.cliFor(testID)
	if r == nil {
		e, _ := c.Get(t.Context(), testID)
		t.Fatal(e.UnavailableReason)
	}
	return c, r
}

func TestCLIProcess(t *testing.T) {
	program, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	program = filepath.Join(program, "sample")
	if b, e := exec.Command("go", "build", "-o", program, "./testdata/cli").CombinedOutput(); e != nil {
		t.Fatal(e, string(b))
	}
	for _, kind := range []string{"device_code", "url", "secret"} {
		t.Run(kind, func(t *testing.T) { testCLILogin(t, program, kind) })
	}
	t.Run("domain", func(t *testing.T) {
		for _, address := range []string{"https://login.example.org.evil.example/device", "http://login.example.org/device", "https://login.example.org@evil.example/"} {
			c, _ := cliFixture(t, program, "device_code", address, "slow")
			if _, err := c.StartSignIn(t.Context(), testID); err == nil {
				t.Fatal(address)
			}
		}
	})
	t.Run("dispatch", func(t *testing.T) { testCLIDispatch(t, program) })
}

func testCLILogin(t *testing.T, program, kind string) {
	c, r := cliFixture(t, program, kind, testURL, "slow")
	ctx := t.Context()
	entry, err := c.Get(ctx, testID)
	if err != nil || !entry.Available || entry.State != cc.Disconnected {
		t.Fatal(entry, err)
	}
	submit := func(ctx context.Context, value string) error {
		_, err := c.SetCredential(ctx, testID, cc.CredentialInput{Fields: map[string]string{"code": value}})
		return err
	}
	for _, action := range []string{"cancel", "restart", "timeout"} {
		r.Timeout = 3 * time.Second
		if action == "timeout" {
			r.Timeout = 400 * time.Millisecond
		}
		if kind == "secret" {
			call, cancel := context.WithCancel(ctx)
			done := make(chan error, 1)
			go func() { done <- submit(call, "slow") }()
			for deadline := time.Now().Add(time.Second); ; {
				state, _ := r.ActiveSignIn()
				active := state == "pending"
				if active {
					break
				}
				if time.Now().After(deadline) {
					cancel()
					t.Fatal("secret login did not start")
				}
				time.Sleep(10 * time.Millisecond)
			}
			switch action {
			case "cancel":
				cancel()
			case "restart":
				if err := submit(ctx, "demo-secret"); err != nil {
					cancel()
					t.Fatal(err)
				}
			}
			err := <-done
			cancel()
			if err == nil {
				t.Fatal(action)
			}
			if action == "restart" {
				if _, err := c.Disconnect(ctx, testID); err != nil {
					t.Fatal(err)
				}
			}
			continue
		}
		s, err := c.StartSignIn(ctx, testID)
		if err != nil || s.URL != testURL || kind == "device_code" && s.Code != "WXYZ-1234" || kind == "url" && s.Code != "" {
			t.Fatal(s, err)
		}
		switch action {
		case "cancel":
			_, err = c.CancelSignIn(ctx, testID, s.ID)
		case "restart":
			next, e := c.StartSignIn(ctx, testID)
			if e != nil || next.ID == s.ID {
				t.Fatal(next, e)
			}
			_, _ = c.CancelSignIn(ctx, testID, s.ID)
			if st, _ := c.SignInStatus(ctx, testID, next.ID); st.State != "pending" {
				t.Fatal(st)
			}
			_, err = c.CancelSignIn(ctx, testID, next.ID)
		case "timeout":
			_, done := r.ActiveSignIn()
			<-done
		}
		if st, _ := c.SignInStatus(ctx, testID, s.ID); err != nil || st.State != "expired" {
			t.Fatal(st, err)
		}
	}
	if e, _ := c.Get(ctx, testID); e.State != cc.Disconnected {
		t.Fatal(e)
	}
	c, r = cliFixture(t, program, kind, testURL, "ok")
	if kind == "secret" {
		if err := submit(ctx, "wrong"); !errors.Is(err, cc.ErrCredentialRejected) {
			t.Fatal(err)
		}
		if err := submit(ctx, "demo-secret"); err != nil {
			t.Fatal(err)
		}
	} else {
		s, err := c.StartSignIn(ctx, testID)
		if err != nil {
			t.Fatal(err)
		}
		_, done := r.ActiveSignIn()
		<-done
		if st, err := c.SignInStatus(ctx, testID, s.ID); err != nil || st.State != "connected" {
			t.Fatal(st, err)
		}
	}
	if e, _ := c.Get(ctx, testID); e.State != cc.Connected || e.SupportsMultipleAccounts {
		t.Fatal(e)
	}
	other := filepath.Join(r.Instance, "private", "cli", "another", "current", "keep")
	cliWrite(t, other, "keep")
	home, _ := r.Home("current")
	if err := os.Symlink(filepath.Dir(other), filepath.Join(home, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Disconnect(ctx, testID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(other); err != nil || string(b) != "keep" {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(other), home); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Disconnect(ctx, testID); err == nil {
		t.Fatal("followed foreign home")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal(err)
	}
}

func testCLIDispatch(t *testing.T, program string) {
	c, r := cliFixture(t, program, "secret", testURL, "ok")
	ctx := t.Context()
	for _, id := range []string{"broken", "github"} {
		e, err := c.Get(ctx, id)
		if err != nil || e.Available || e.UnavailableReason == "" {
			t.Fatal(e, err)
		}
	}
	if !c.IsBuiltin(testID) || len(c.Search(ctx, "demo_cli", true)) != 1 {
		t.Fatal("not discoverable")
	}
	if _, e := c.SetCredential(ctx, testID, cc.CredentialInput{Fields: map[string]string{"code": "demo-secret"}}); e != nil {
		t.Fatal(e)
	}
	var probes atomic.Int32
	r.Run = func(ctx context.Context, p cc.CLIProcess) (int, error) {
		if p.Argv[0] == "status" {
			probes.Add(1)
		}
		return hostexec.RunCLI(ctx, p)
	}
	for range 4 {
		_, _ = c.Get(ctx, testID)
	}
	if probes.Load() != 0 {
		t.Fatal("no status caching")
	}
	plan := func(in cc.Invocation) cc.InvocationPlan {
		t.Helper()
		p, err := c.PrepareInvocation(ctx, testID, in)
		if err != nil {
			t.Fatal(in, err)
		}
		return p
	}
	invoke := func(words ...string) (json.RawMessage, error) {
		t.Helper()
		in := cc.Invocation{Foreground: true, Argv: words}
		return c.InvokeApproved(ctx, testID, in, plan(in).Digest)
	}
	t.Setenv("SPROUT_CLI_PRIVATE", "do-not-copy")
	input := cc.Invocation{Argv: []string{"pr", "list", "--", "$(touch hack)", "a b", "; pwd", "$HOME", ""}}
	p := plan(input)
	if !p.BackgroundRead || p.Mode != "allow" || p.Method != "sample.read" || !strings.Contains(p.Summary, "a b") {
		t.Fatal(p)
	}
	raw, err := c.InvokeApproved(ctx, testID, input, p.Digest)
	var result struct {
		ExitCode int
		Stdout   struct {
			Argv, Env []string
			Stdin     string
		}
		Stderr string
	}
	if err != nil || json.Unmarshal(raw, &result) != nil || result.ExitCode != 0 || !slices.Equal(result.Stdout.Argv, input.Argv) || result.Stderr != "notes\n" || result.Stdout.Stdin != "" || strings.Contains(string(raw), "do-not-copy") {
		t.Fatalf("%s %v", raw, err)
	}
	home, _ := r.Home("current")
	for _, kv := range []string{"HOME=" + home, "XDG_CONFIG_HOME=" + home + "/.config", "SAMPLE_CFG=" + home + "/cfg"} {
		if !slices.Contains(result.Stdout.Env, kv) {
			t.Fatal(result.Stdout.Env)
		}
	}
	for _, words := range [][]string{{"pr", "listing"}, {"pr list"}, {"--all", "pr", "list"}, {"unmapped"}} {
		if x := plan(cc.Invocation{Foreground: true, Argv: words}); x.Mode != "ask" || x.BackgroundRead || words[0] != "pr" && x.Method != "" {
			t.Fatal(x)
		}
		if _, e := c.PrepareInvocation(ctx, testID, cc.Invocation{Argv: words}); !errors.Is(e, cc.ErrPermissionDenied) {
			t.Fatal(words, e)
		}
	}
	if _, err := c.PrepareInvocation(ctx, testID, cc.Invocation{Foreground: true, Argv: []string{"status"}}); !errors.Is(err, cc.ErrPermissionDenied) {
		t.Fatal(err)
	}
	if _, err := c.PrepareInvocation(ctx, testID, cc.Invocation{Foreground: true, Argv: []string{"pr", "list", "--token", "demo"}}); !errors.Is(err, cc.ErrInvalidInvocation) {
		t.Fatal("credential flag must not enter an approval summary", err)
	}
	if _, err := c.PrepareInvocation(ctx, "mail", input); !errors.Is(err, cc.ErrInvalidInvocation) {
		t.Fatal(err)
	}
	if _, err := c.PrepareInvocation(ctx, testID, cc.Invocation{Foreground: true, Command: "pr list"}); !errors.Is(err, cc.ErrInvalidInvocation) {
		t.Fatal(err)
	}
	changed := input
	changed.Argv = []string{"pr", "list", "changed"}
	if _, err := c.InvokeApproved(ctx, testID, changed, p.Digest); !errors.Is(err, cc.ErrPermissionDenied) {
		t.Fatal(err)
	}
	tree, _ := c.MethodPermissions(ctx, testID)
	for _, mode := range []string{"ask", "deny", "allow"} {
		tree, err = c.SetMethodPermission(ctx, testID, cc.MethodPermissionChange{Revision: tree.Revision, MethodID: "sample.read", Mode: mode})
		if err != nil {
			t.Fatal(err)
		}
		in := cc.Invocation{Foreground: true, Argv: input.Argv}
		current := plan(in)
		if current.Mode != mode {
			t.Fatal(current, mode)
		}
		in.IgnoreOverrides = true
		effective := plan(in)
		if effective.Mode != "allow" {
			t.Fatal("foreground default lost", mode, effective)
		}
		if _, e := c.InvokeApproved(ctx, testID, in, effective.Digest); e != nil {
			t.Fatal(mode, e)
		}
		if mode != "allow" {
			if _, e := c.InvokeApproved(ctx, testID, in, current.Digest); !errors.Is(e, cc.ErrPermissionDenied) {
				t.Fatal("wrong mode reused", e)
			}
			in.Foreground = false
			if _, e := c.PrepareInvocation(ctx, testID, in); !errors.Is(e, cc.ErrPermissionDenied) {
				t.Fatal("background ignored method overrides", e)
			}
		}
		_, cmds, e := c.CLICommands(ctx, testID, false)
		if e != nil || !slices.ContainsFunc(cmds, func(cmd cc.Command) bool { return cmd.Name == "pr list" && cmd.Permission == mode }) {
			t.Fatal(e, cmds)
		}
		if _, e := c.InvokeApproved(ctx, testID, input, p.Digest); !errors.Is(e, cc.ErrPermissionDenied) {
			t.Fatal(mode, e)
		}
	}
	saved := r.Resolve
	old := plan(input)
	newProgram := filepath.Join(filepath.Dir(program), "newProgram")
	if err := os.Link(program, newProgram); err != nil {
		t.Fatal(err)
	}
	r.Resolve = func(string) (string, error) { return newProgram, nil }
	if _, e := c.InvokeApproved(ctx, testID, input, old.Digest); !errors.Is(e, cc.ErrPermissionDenied) {
		t.Fatal(e)
	}
	if _, err := invoke("pr", "list"); err != nil {
		t.Fatal("new path", err)
	}
	r.Resolve = saved
	manual := filepath.Join(r.Instance, "extensions", "connectors", testID, "CONNECTOR.md")
	p = plan(input)
	cliWrite(t, manual, "new")
	if _, e := c.InvokeApproved(ctx, testID, input, p.Digest); !errors.Is(e, cc.ErrPermissionDenied) {
		t.Fatal(e)
	}
	cliWrite(t, manual, "一份完整的说明\n")
	user := filepath.Join(filepath.Dir(program), "user", ".config", "private")
	instance := filepath.Join(r.Instance, "secret")
	sibling := filepath.Join(r.Instance, "private", "cli", "other", "secret")
	visible := filepath.Join(r.Assistant, "memory", "note")
	for _, path := range []string{user, instance, sibling, visible} {
		cliWrite(t, path, "data")
	}
	if err := os.Symlink(instance, filepath.Join(r.Assistant, "alias")); err != nil {
		t.Fatal(err)
	}
	raw, err = invoke("files", user, instance, sibling, visible, filepath.Join(r.Assistant, "alias"))
	if err != nil || !strings.Contains(string(raw), `"stdout":"|||data||"`) {
		t.Fatalf("%s %v", raw, err)
	}
	for _, word := range []string{"unsafe", "token", "overflow"} {
		if raw, err := invoke(word); !errors.Is(err, cc.ErrResponseWithheld) || len(raw) != 0 {
			t.Fatalf("%s: %v", word, err)
		}
	}
	if files, _ := os.ReadDir(filepath.Join(r.Assistant, "tmp")); len(files) > 0 {
		t.Fatal("uninspected spill")
	}
	raw, err = invoke("large")
	var file struct {
		Stdout struct {
			Size       int
			Path, Head string
		}
	}
	if err != nil || json.Unmarshal(raw, &file) != nil || file.Stdout.Size != 90000 || len(file.Stdout.Head) != 2048 {
		t.Fatal(err, file)
	}
	if b, e := os.ReadFile(file.Stdout.Path); e != nil || len(b) != 90000 {
		t.Fatal(e)
	}
	if raw, e := invoke("nonzero"); e != nil || !strings.Contains(string(raw), `"exitCode":9`) {
		t.Fatal(e, string(raw))
	}
	fork := cc.Invocation{Foreground: true, Argv: []string{"fork"}}
	timeout, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	defer cancel()
	if got, e := c.InvokeApproved(timeout, testID, fork, plan(fork).Digest); !errors.Is(e, cc.ErrInvocationUnknown) {
		t.Fatal(string(got), e)
	}
	if _, e := os.Stat(filepath.Join(home, "started")); e != nil {
		t.Fatal(e)
	}
	time.Sleep(1200 * time.Millisecond)
	if _, e := os.Stat(filepath.Join(home, "escaped")); !os.IsNotExist(e) {
		t.Fatal("child survived")
	}
	if _, err := invoke("gone"); !errors.Is(err, cc.ErrConnect) {
		t.Fatal(err)
	}
	if entry, _ := c.Get(ctx, testID); !entry.NeedsReauth || !slices.Contains(entry.AllowedActions, "connect") {
		t.Fatal(entry)
	}
}
