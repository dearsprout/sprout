// Package cli runs connectors in isolated command-line program homes.
package cli

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

type Runtime struct {
	ID, Instance, Assistant, Binary string
	installer                       cliInstaller
	source                          fs.FS
	Digest                          [32]byte
	Options                         Options
	Manual                          string
	Icon                            []byte
	Run                             cc.CLIRunner
	Resolve                         func(string) (string, error)
	Lifetime                        context.Context
	Timeout                         time.Duration

	// Serialize calls, status probes and home replacement. The separate lock
	// allows cancellation and polling while the sign-in subprocess is running.
	gate        chan struct{}
	Program     string // last path checked under gate; part of the approval digest
	lastProgram string // paired with last under mu
	cached      Status
	last        Status // published under mu for listing while a call holds the gate
	until       time.Time
	Generation  string
	control, mu sync.Mutex
	signIn      *auth.Attempt
}

type Status struct {
	Installation                                  *cc.Installation
	Available, RemoteConnected, RemoteNeedsReauth bool
	UnavailableReason                             string
}

func New(ctx context.Context, id, instance, assistant string, source fs.FS, run cc.CLIRunner, resolve func(string) (string, error), download http.RoundTripper) *Runtime {
	r := &Runtime{ID: id, Instance: instance, Assistant: assistant, source: source, Run: run, Resolve: resolve, Lifetime: ctx, gate: make(chan struct{}, 1), Timeout: 10 * time.Minute}
	r.installer.transport = download
	return r
}

func (r *Runtime) Source() (Files, error) {
	if !cliID.MatchString(r.ID) {
		return Files{}, errors.New("CLI 目录名仅支持小写字母、数字、下划线和连字符")
	}
	var err error
	r.Instance, err = filepath.EvalSymlinks(r.Instance)
	if err != nil || !filepath.IsAbs(r.Instance) || r.Instance == "/" || !filepath.IsAbs(r.Assistant) || r.Assistant == "/" {
		return Files{}, cc.ErrUnavailable
	}
	return ReadSource(r.Instance, r.ID, r.source)
}

func (r *Runtime) Configure(files Files, options Options, binary string) {
	r.Options, r.Digest, r.Manual, r.Icon = options, files.Digest, string(files.Manual), files.Icon
	r.Binary = binary
	if options.install != nil {
		r.cleanInstalls()
	}
}
func (r *Runtime) Unchanged() bool {
	f, err := ReadSource(r.Instance, r.ID, r.source)
	return err == nil && f.Digest == r.Digest
}

func (r *Runtime) Executable() string {
	if path, err := r.Resolve(r.Binary); err == nil && path != "" {
		return path
	}
	if r.Options.install != nil {
		return r.InstalledProgram()
	}
	return ""
}

func (r *Runtime) current(program string) bool {
	return program != "" && r.Unchanged() && r.Executable() == program
}

// Acquire holds the same home generation through approval checks and invocation.
func (r *Runtime) Acquire(ctx context.Context) error {
	select {
	case r.gate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-r.Lifetime.Done():
		return cc.ErrUnavailable
	}
}
func (r *Runtime) Release() {
	r.mu.Lock()
	r.last, r.lastProgram = r.cached, r.Program
	if r.until.IsZero() {
		r.last = Status{}
	}
	r.mu.Unlock()
	<-r.gate
}

// The parent is never mounted in the sandbox. Use rooted operations and
// reject links at every level before launch, promotion and deletion.
func (r *Runtime) directory() (*os.Root, error) {
	if !cliID.MatchString(r.ID) {
		return nil, cc.ErrUnavailable
	}
	root, err := os.OpenRoot(r.Instance)
	if err != nil {
		return nil, err
	}
	for _, part := range []string{"private", "cli", r.ID} {
		if err = root.Mkdir(part, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			root.Close()
			return nil, err
		}
		st, err := root.Lstat(part)
		if err != nil || !st.IsDir() {
			root.Close()
			return nil, cc.ErrUnavailable
		}
		child, err := root.OpenRoot(part)
		root.Close()
		if err != nil {
			return nil, err
		}
		root = child
	}
	return root, nil
}
func (r *Runtime) Home(slot string) (string, error) {
	root, err := r.directory()
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err = root.Mkdir(slot, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	st, err := root.Lstat(slot)
	if err != nil || !st.IsDir() || st.Mode().Perm() != 0700 {
		return "", cc.ErrUnavailable
	}
	return filepath.Join(root.Name(), slot), nil
}
func (r *Runtime) process(ctx context.Context, program, slot string, argv []string, assistant string, stdin io.Reader, out, stderr io.Writer) (int, error) {
	if !r.current(program) {
		return -1, cc.ErrUnavailable
	}
	home, err := r.Home(slot)
	if err != nil {
		return -1, cc.ErrUnavailable
	}
	return r.Run(ctx, cc.CLIProcess{Program: program, Home: home, Argv: argv, Env: r.environment(home), AssistantHome: assistant, Stdin: stdin, Stdout: out, Stderr: stderr})
}
func (r *Runtime) environment(home string) []string {
	env := []string{"HOME=" + home, "PATH=/usr/bin:/bin", "LANG=en_US.UTF-8", "TMPDIR=" + home, "XDG_CONFIG_HOME=" + home + "/.config", "XDG_CACHE_HOME=" + home + "/.cache", "XDG_DATA_HOME=" + home + "/.local/share", "XDG_STATE_HOME=" + home + "/.local/state", "XDG_RUNTIME_DIR=" + home}
	// Programs need the service's own way out to the network. Without it a
	// sign-in on a host behind a proxy waits until it times out.
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	for k, v := range r.Options.Env {
		env = append(env, k+"="+strings.ReplaceAll(v, "${HOME}", home))
	}
	return env
}
func (r *Runtime) probe(ctx context.Context, program, slot string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	code, err := r.process(ctx, program, slot, r.Options.Status, "", nil, io.Discard, io.Discard)
	return code == 0, err
}
func (r *Runtime) Status(ctx context.Context) (Status, error) {
	// A long-running CLI must not stall listing unrelated connectors.
	select {
	case r.gate <- struct{}{}:
	default:
		if !r.Unchanged() {
			return changedCLI, nil
		}
		program := r.Executable()
		if program == "" {
			return r.missing(), nil
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.last.Available && r.lastProgram == program {
			return r.last, nil
		}
		return Status{UnavailableReason: "正在运行，请稍后刷新"}, nil
	}
	defer r.Release()
	return r.StatusLocked(ctx, false), nil
}

// StatusLocked requires the command gate.
func (r *Runtime) StatusLocked(ctx context.Context, force bool) Status {
	if !r.Unchanged() {
		return changedCLI
	}
	program := r.Executable()
	if r.Program != program {
		r.Program = program
		r.until = time.Time{}
	}
	if program == "" {
		return r.missing()
	}
	if !force && time.Now().Before(r.until) {
		return r.cached
	}
	ok, err := r.probe(ctx, program, "current")
	if err != nil {
		return Status{UnavailableReason: "暂时无法检查登录状态"}
	}
	if !ok && (r.cached.RemoteConnected || r.cached.RemoteNeedsReauth) {
		r.cached.RemoteNeedsReauth = true
	}
	if ok {
		r.cached.RemoteNeedsReauth = false
	}
	r.cached.Available, r.cached.RemoteConnected = true, ok
	r.until = time.Now().Add(time.Minute)
	return r.cached
}
func (r *Runtime) Connection() cc.Connection {
	if r.Options.Login.Type == "secret" {
		return cc.Connection{Type: "credential", ConnectionForm: cc.ConnectionForm{Steps: []string{}, Fields: []cc.ConnectionField{{ID: "code", Kind: "secret", Label: "密钥", Placeholder: "填写密钥"}}}}
	}
	return cc.Connection{Type: "sign_in", SignInType: r.Options.Login.Type, Label: "登录", ConnectionForm: cc.ConnectionForm{Steps: []string{}}}
}

func (r *Runtime) Disconnect(ctx context.Context) error {
	r.control.Lock()
	defer r.control.Unlock()
	r.stop("")
	if err := r.Acquire(ctx); err != nil {
		return err
	}
	defer r.Release()
	root, err := r.directory()
	if err != nil {
		return cc.ErrUnavailable
	}
	defer root.Close()
	if st, e := root.Lstat("current"); e == nil && !st.IsDir() || e != nil && !errors.Is(e, fs.ErrNotExist) {
		return cc.ErrUnavailable
	}
	logout, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	// Even a failed or offline provider must not retain a usable local session.
	_, _ = r.process(logout, r.Executable(), "current", r.Options.Logout, "", nil, io.Discard, io.Discard)
	if root.RemoveAll("current") != nil || root.RemoveAll("pending") != nil {
		return cc.ErrUnavailable
	}
	r.cached = Status{Available: true}
	r.until = time.Now().Add(time.Minute)
	r.Generation = auth.NewID()
	return nil
}
