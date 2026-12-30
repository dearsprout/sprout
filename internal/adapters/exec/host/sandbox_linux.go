//go:build linux

package host

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
)

func sandboxArgs(cfg Config, req hostport.Request) []string {
	args := []string{"--unshare-all", "--die-with-parent", "--new-session", "--cap-drop", "ALL", "--clearenv"}
	// Only executable/library trees are visible; no host /etc, /home, /run,
	// credentials, daemon state or sockets. Bind the assistant home once.
	for _, item := range []string{"/usr/bin", "/usr/lib", "/usr/lib64", "/bin", "/lib", "/lib64"} {
		if req.Prepared != nil && (item == "/usr/bin" || item == "/bin") {
			continue
		}
		if _, e := os.Stat(item); e == nil {
			args = append(args, "--ro-bind", item, item)
		}
	}
	args = append(args, "--proc", "/proc", "--dev", "/dev", "--size", strconv.FormatInt(cfg.TmpBytes, 10), "--tmpfs", "/tmp")
	bind := "--ro-bind"
	if req.Prepared == nil || req.Prepared.CanWriteHome() {
		bind = "--bind"
	}
	if cfg.Instance != "" && inside(cfg.Instance, cfg.AssistantHome) {
		// A link to a hidden sibling must not create a file in a writable
		// placeholder directory, even when the instance lives under /tmp.
		args = cfg.bindInsideInstanceMask(args, bind)
	} else {
		args = append(args, bind, cfg.AssistantHome, cfg.AssistantHome)
	}
	args = append(args, "--chdir", req.Cwd,
		"--setenv", "HOME", cfg.UserHome, "--setenv", "PATH", "/usr/bin:/bin", "--setenv", "LANG", "C.UTF-8")
	if req.PTY {
		args = append(args, "--setenv", "TERM", "xterm-256color")
	}
	keys := make([]string, 0, len(req.Env))
	for k := range req.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "--setenv", k, req.Env[k])
	}
	if req.PTY {
		// Acquire the fresh slave as a controlling terminal inside the sandbox,
		// so control chords target the payload's foreground process group.
		return append(args, "--", "/usr/bin/setsid", "--wait", "--ctty", "/bin/sh", "-c", req.Command)
	}
	return append(args, "--", "/bin/sh", "-c", req.Command)
}

func probe(ctx context.Context, cfg Config) error {
	if !filepath.IsAbs(cfg.Bwrap) {
		return execcontract.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, cfg.Bwrap, sandboxArgs(cfg, hostport.Request{Command: "test ! -e /etc/passwd && test ! -e /run && test -d .", Cwd: cfg.AssistantHome})...)
	cmd.Env = []string{"LANG=C.UTF-8"}
	cmd.Dir = "/"
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%w: Linux namespace probe failed", execcontract.ErrUnavailable)
	}
	return nil
}

func launch(ctx context.Context, cfg Config, req hostport.Request, group *processGroup, stdout, stderr io.Writer, observation *exitObservation) (*exec.Cmd, *os.File, func() error, func() error, error) {
	if err := workspaceBoundary(ctx, cfg.AssistantHome); err != nil {
		return nil, nil, nil, nil, err
	}
	args := sandboxArgs(cfg, req)
	for i, arg := range args {
		if arg == "--" {
			args = args[:i]
			break
		}
	}
	c := req.Prepared
	helper := "/sprout"
	if c != nil && !c.Automatic() {
		var err error
		if cfg.watcherDir != "" {
			args = linuxWatcher(cfg)
		} else {
			args, err = linuxShell(cfg, req)
		}
		if err != nil {
			return nil, nil, nil, nil, err
		}
		helper = "/run/sprout"
	} else if c != nil && c.SystemQuery() {
		switch c.Name {
		case "sw_vers", "system_profiler", "vm_stat":
			return nil, nil, nil, nil, execcontract.ErrUnavailable
		case "sysctl":
			// Bind the selected executable below.
		}
	} else if c != nil && c.Name == "df" {
		// / in a fresh mount namespace is a tmpfs. Use a read-only bind
		// known to be on the host root filesystem, never expose host /.
		for i, arg := range c.Args {
			if arg != "/" {
				continue
			}
			var root, ref syscall.Stat_t
			if syscall.Stat("/", &root) != nil || syscall.Stat("/usr/bin/df", &ref) != nil || root.Dev != ref.Dev {
				return nil, nil, nil, nil, execcontract.ErrUnavailable
			}
			c.Args[i] = "/usr/bin/df"
		}
	}
	mode := "pipe"
	if req.PTY {
		mode = "pty"
	}
	var program string
	var argv []string
	if c != nil && c.Automatic() {
		var programs []string
		var err error
		program, argv, programs, err = literalPlan(*c)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		for _, path := range programs {
			args = append(args, "--ro-bind", path, path)
		}
		if len(c.Steps) > 0 && program != "/bin/bash" {
			args = append(args, "--ro-bind", program, "/bin/bash")
		}
	}
	if c != nil {
		paths, err := credentialMasks(ctx, cfg, !c.Automatic() && cfg.watcherDir == "")
		if err != nil {
			return nil, nil, nil, nil, err
		}
		for _, m := range paths {
			if m.dir {
				args = append(args, "--perms", "0000", "--tmpfs", m.path, "--remount-ro", m.path)
			} else {
				args = append(args, "--ro-bind", "/dev/null", m.path)
			}
		}
	}
	args = append(args, "--ro-bind", cfg.Supervisor, helper)
	if cfg.watcherDir != "" {
		args = append(args, "--remount-ro", "/")
	}
	args = append(args, "--", helper, SupervisorCommand)
	if c != nil && !c.Automatic() {
		args = append(args, "argv", "/bin/bash", "--noprofile", "--norc", "-c", c.Raw)
	} else if c != nil {
		args = append(args, "argv", program)
		args = append(args, argv...)
	} else {
		args = append(args, mode, req.Command)
	}
	statusRead, statusWrite, err := os.Pipe()
	if err != nil {
		return nil, nil, nil, nil, err
	}
	defer statusWrite.Close()
	cmd := exec.CommandContext(ctx, cfg.Bwrap, args...)
	cmd.ExtraFiles = []*os.File{statusWrite}
	wrapWait := func(wait func() error) func() error {
		return func() error {
			err := wait()
			_ = statusRead.SetReadDeadline(time.Now().Add(time.Second))
			*observation = readExitObservation(statusRead)
			statusRead.Close()
			return err
		}
	}
	cmd.Env = []string{"LANG=C.UTF-8"}
	cmd.Dir = "/"
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if group != nil {
		cmd.SysProcAttr.UseCgroupFD = true
		cmd.SysProcAttr.CgroupFD = int(group.fd.Fd())
	}
	if req.PTY {
		c, input, wait, drain, err := startTerminal(cmd, stdout)
		if err != nil {
			statusRead.Close()
			return c, input, wait, drain, err
		}
		return c, input, wrapWait(wait), drain, nil
	}
	read, write, err := os.Pipe()
	if err != nil {
		statusRead.Close()
		return nil, nil, nil, nil, err
	}
	cmd.Stdin = read
	// Killing bwrap tears down the PID namespace including setsid descendants;
	// no host PID scan or untrusted PID from a recovered record is involved.
	wait, err := startOwned(cmd)
	if err != nil {
		read.Close()
		write.Close()
		statusRead.Close()
		return nil, nil, nil, nil, err
	}
	read.Close()
	return cmd, write, wrapWait(wait), nil, nil
}

// Use a private PID tree and IPC namespace even when sharing IP connectivity.
// Never expose the daemon's procfs, control sockets or supervisor descriptors.
func linuxShell(cfg Config, req hostport.Request) ([]string, error) {
	if !filepath.IsAbs(cfg.Instance) || cfg.Instance == "/" || !filepath.IsAbs(cfg.UserHome) || cfg.UserHome == "/" || req.PTY || len(req.Env) != 0 {
		return nil, execcontract.ErrInvalid
	}
	args := []string{"--unshare-all", "--share-net", "--die-with-parent", "--new-session", "--cap-drop", "ALL", "--clearenv", "--bind", "/", "/"}
	if cfg.sharedProgramDir() {
		dir := filepath.Dir(cfg.Supervisor)
		args = append(args, "--ro-bind", dir, dir, "--ro-bind", "/dev/null", cfg.Supervisor)
	}
	args = append(args, "--proc", "/proc", "--dev", "/dev", "--tmpfs", "/run")
	for _, kv := range shellEnvironment(cfg) {
		k, v, _ := strings.Cut(kv, "=")
		args = append(args, "--setenv", k, v)
	}
	paths := append(cfg.privatePaths(), "/var/spool/cron", "/var/spool/at", "/etc/shadow", "/etc/gshadow")
	// A service account cannot stat children of /root. Mask the directory
	// itself, unless it is the configured home (already handled above).
	if cfg.UserHome != "/root" && !inside("/root", cfg.Instance) && !inside("/root", cfg.AssistantHome) {
		paths = append(paths, "/root")
	}
	if !inside(cfg.Instance, cfg.StateDir) {
		paths = append(paths, cfg.StateDir)
	}
	for _, name := range paths {
		if inside(cfg.Instance, name) {
			continue
		}
		info, err := os.Stat(name)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		path, err := filepath.EvalSymlinks(name)
		if err != nil || path == "/" {
			return nil, execcontract.ErrInvalid
		}
		if info.IsDir() {
			args = append(args, "--perms", "0000", "--tmpfs", path, "--remount-ro", path)
		} else {
			args = append(args, "--ro-bind", "/dev/null", path)
		}
	}
	args = cfg.bindInsideInstanceMask(args, "--bind")
	return append(args, "--chdir", req.Cwd), nil
}

// Hide the instance before binding the home, which may be nested inside it.
// The non-recursive remount leaves the home's own mount permissions intact.
func (cfg Config) bindInsideInstanceMask(args []string, bind string) []string {
	return append(args, "--tmpfs", cfg.Instance, bind, cfg.AssistantHome, cfg.AssistantHome, "--remount-ro", cfg.Instance)
}

// Mount a minimal runtime, not the host root. The private copy is the only
// writable filesystem mount. A non-recursive remount protects the root tmpfs.
func linuxWatcher(cfg Config) []string {
	args := []string{"--unshare-all", "--share-net", "--die-with-parent", "--new-session", "--cap-drop", "ALL", "--clearenv"}
	for _, path := range []string{"/usr/bin", "/usr/lib", "/usr/lib64", "/usr/share", "/bin", "/lib", "/lib64", "/etc/ssl/certs", "/etc/resolv.conf", "/etc/hosts", "/etc/nsswitch.conf", "/dev/null", "/dev/urandom"} {
		if _, err := os.Stat(path); err == nil {
			args = append(args, "--ro-bind", path, path)
		}
	}
	state := filepath.Join(cfg.watcherDir, "state")
	return append(args, "--ro-bind", cfg.AssistantHome, cfg.AssistantHome, "--ro-bind", cfg.watcherDir, cfg.watcherDir,
		"--bind", state, state, "--setenv", "WATCHER_STATE_DIR", state, "--setenv", "PATH", "/usr/bin:/bin:/usr/sbin:/sbin", "--setenv", "LANG", "C.UTF-8",
		"--chdir", cfg.AssistantHome, "--dir", "/run")
}
