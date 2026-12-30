package host

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
)

const sandboxExec = "/usr/bin/sandbox-exec"

// Paths are parameters, never interpolated into the policy program. Only
// Apple's selected executable is mapped. No fork, IPC, network or task access.
const baseSeatbelt = `(version 1)
(deny default)
(import "dyld-support.sb")
(allow process-exec (literal (param "PROGRAM")))
(allow sysctl-read)
(allow file-read-metadata (literal "/") (literal "/dev/null"))
(allow file-read* file-map-executable
  (literal (param "PROGRAM"))
  (subpath "/usr/lib") (subpath "/System/Library") (subpath "/usr/share/locale"))
`
const assistantRead = `(allow file-read* (subpath (param "ASSISTANT")))
`

const seatbelt = baseSeatbelt + assistantRead

// The default denial keeps task ports, Apple events and arbitrary service
// lookups unavailable. The profile is inherited across fork and exec.
const hostProfile = `(version 1)
(deny default)
(import "dyld-support.sb")
(allow file-read* file-map-executable sysctl-read process-fork)
` + networkServices + `(deny file-read* file-write* file-map-executable
 (require-all (subpath (param "INSTANCE")) (require-not (subpath (param "ASSISTANT"))))
 (subpath (param "STATE"))
 (subpath "/Library/Keychains")
 (subpath "/private/var/at")
 (subpath "/private/var/cron")
 (subpath "/Library/LaunchDaemons") (subpath "/Library/LaunchAgents")
 (regex #"/Library/LaunchAgents(/|$)")
 (regex #"/([.]ssh|[.]aws|[.]gnupg|[.]kube|[.]docker|[.]netrc|[.]npmrc|[.]git-credentials|[.]config/gcloud)(/|$)")
 (regex #"/Library/(Keychains|Safari|Cookies|WebKit|Containers/com[.]apple[.]Safari|Application Support/(Google/Chrome|Chromium|Firefox|Microsoft Edge|BraveSoftware|Arc|company[.]thebrowser[.]Browser))(/|$)"))
`

const networkServices = `(allow mach-lookup
 (global-name "com.apple.system.logger")
 (global-name "com.apple.system.notification_center")
 (global-name "com.apple.system.opendirectoryd.libinfo")
 (global-name "com.apple.system.opendirectoryd.membership")
 (global-name "com.apple.system.config.network_change")
 (global-name "com.apple.SystemConfiguration.configd")
 (global-name "com.apple.dnssd.service"))
`

const shellAccess = `
(allow process-exec file-write*)
(allow network-outbound network-inbound (remote ip))
(allow network-bind (local ip))
(allow signal (target same-sandbox))
`

const watcherProfile = `(version 1)
(deny default)
(import "dyld-support.sb")
(allow process-fork process-exec sysctl-read)
(allow file-read-metadata (literal "/") (literal "/private") (literal "/dev"))
(allow file-read* file-map-executable
 (subpath "/System") (subpath "/usr") (subpath "/bin") (subpath "/sbin")
 (subpath "/opt/homebrew") (subpath "/Library/Developer")
 (subpath "/private/etc/ssl") (literal "/private/etc/hosts") (literal "/private/etc/resolv.conf")
 (literal "/private/var/select/sh") (literal "/dev/null") (literal "/dev/urandom") (literal "/dev/random")
 (subpath (param "ASSISTANT")) (literal (param "CHECK")))
(deny file-read* file-map-executable
 (require-all (subpath (param "INSTANCE")) (require-not (subpath (param "ASSISTANT")))))
(allow file-read* (literal (param "CHECK")))
(allow file-read* file-write* (subpath (param "COPY")))
(allow file-write-data (literal "/dev/null"))
(allow network-outbound (remote ip))
(allow signal (target same-sandbox))
` + networkServices

func darwinArgs(cfg Config, c execcontract.Command) ([]string, error) {
	var program string
	var programs []string
	if c.Automatic() {
		var err error
		program, c.Args, programs, err = literalPlan(c)
		if err != nil {
			return nil, err
		}
	}
	profile := seatbelt
	args := []string{"-D", "ASSISTANT=" + cfg.AssistantHome}
	if c.SystemQuery() || !c.Automatic() {
		if !filepath.IsAbs(cfg.UserHome) || cfg.UserHome == "/" || !filepath.IsAbs(cfg.Instance) || cfg.Instance == "/" || !filepath.IsAbs(cfg.StateDir) {
			return nil, execcontract.ErrInvalid
		}
		args = append(args, "-D", "INSTANCE="+cfg.Instance, "-D", "STATE="+cfg.StateDir)
		profile = hostProfile
		if c.SystemQuery() {
			profile += `(allow process-exec (literal (param "PROGRAM")) (subpath "/System/Library"))`
			if c.Name == "system_profiler" {
				profile += `(allow mach-lookup iokit-open)`
			}
		} else {
			program = "/bin/bash"
			c.Args = []string{"--noprofile", "--norc", "-c", c.Raw}
			// Put explicit denials after the broad shell grants.
			if cfg.watcherDir != "" {
				args = append(args, "-D", "CHECK="+filepath.Join(cfg.watcherDir, "check"), "-D", "COPY="+filepath.Join(cfg.watcherDir, "state"))
				profile = watcherProfile
			} else {
				profile = strings.Replace(profile, "(deny file-read*", shellAccess+"(deny file-read*", 1)
			}
		}
		if cfg.sharedProgramDir() {
			args = append(args, "-D", "INSTALL="+filepath.Dir(cfg.Supervisor), "-D", "SERVICE="+cfg.Supervisor)
			profile += `
(deny file-write* (require-all (subpath (param "INSTALL")) (require-not (subpath (param "ASSISTANT")))))
(deny file-read* file-map-executable (literal (param "SERVICE")))`
		}
		for i, path := range cfg.privatePaths() {
			key := "PRIVATE_" + strconv.Itoa(i)
			args = append(args, "-D", key+"="+path)
			profile += "\n(deny file-read* file-write* file-map-executable (subpath (param \"" + key + "\")))"
		}
	} else if c.CanWriteHome() {
		profile += `(allow file-write* (subpath (param "ASSISTANT")))`
	}
	if len(c.Steps) > 0 {
		profile += `
(allow process-fork)
(allow file-read-metadata (literal "/bin") (literal "/usr") (literal "/usr/bin") (literal "/dev"))
(allow file-read* file-write* (literal "/dev/null"))
`
		for i, path := range programs[1:] {
			key := "STEP_" + strconv.Itoa(i)
			args = append(args, "-D", key+"="+path)
			profile += "\n(allow process-exec file-read* file-map-executable (literal (param \"" + key + "\")))"
		}
	}
	profile += credentialDenials
	args = append(args, "-D", "PROGRAM="+program, "-p", profile, program)
	return append(args, c.Args...), nil
}

func environment(cfg Config) []string {
	return []string{"HOME=" + cfg.UserHome, "LANG=C", "PATH=/usr/bin:/bin"}
}

func probe(ctx context.Context, cfg Config) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// Probe the actual helper as well as Seatbelt. A missing or stale
	// supervisor must not advertise a working command host.
	request := hostport.Request{Cwd: cfg.AssistantHome, Prepared: &execcontract.Command{Name: "df", Args: []string{"-h", "/"}}}
	var exit exitObservation
	_, input, wait, _, err := launch(ctx, cfg, request, nil, io.Discard, io.Discard, &exit)
	if err != nil {
		return err
	}
	input.Close()
	if err = wait(); err != nil || exit.code == nil || *exit.code != 0 {
		return fmt.Errorf("%w: Seatbelt supervisor probe failed", execcontract.ErrUnavailable)
	}
	return nil
}

func launch(ctx context.Context, cfg Config, req hostport.Request, _ *processGroup, stdout, stderr io.Writer, observation *exitObservation) (*exec.Cmd, *os.File, func() error, func() error, error) {
	if req.PTY || len(req.Env) != 0 || req.Prepared == nil {
		return nil, nil, nil, nil, execcontract.ErrInvalid
	}
	args, err := darwinArgs(cfg, *req.Prepared)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if err = workspaceBoundary(ctx, cfg.AssistantHome); err != nil {
		return nil, nil, nil, nil, err
	}
	// The supervisor owns the child even if the server dies before the next
	// receipt. FD 3 returns the exit status. EOF on FD 4 is the stop signal.
	status, report, err := os.Pipe()
	if err != nil {
		return nil, nil, nil, nil, err
	}
	defer report.Close()
	watch, stop, err := os.Pipe()
	if err != nil {
		status.Close()
		return nil, nil, nil, nil, err
	}
	defer watch.Close()
	input, writer, err := os.Pipe()
	if err != nil {
		status.Close()
		stop.Close()
		return nil, nil, nil, nil, err
	}
	defer input.Close()
	cmd := exec.CommandContext(ctx, cfg.Supervisor, append([]string{SupervisorCommand}, args...)...)
	cmd.Dir, cmd.Env = req.Cwd, environment(cfg)
	if !req.Prepared.Automatic() {
		cmd.Env = shellEnvironment(cfg)
		if cfg.watcherDir != "" {
			cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin:/opt/homebrew/bin", "LANG=en_US.UTF-8", "WATCHER_STATE_DIR=" + filepath.Join(cfg.watcherDir, "state")}
		}
	}
	if req.Prepared.SystemQuery() {
		cmd.Env = []string{"HOME=" + cfg.UserHome}
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = input, stdout, stderr
	cmd.ExtraFiles = []*os.File{report, watch}
	cmd.Cancel = stop.Close
	cmd.WaitDelay = 2 * time.Second
	if err = cmd.Start(); err != nil {
		status.Close()
		stop.Close()
		writer.Close()
		return nil, nil, nil, nil, err
	}
	return cmd, writer, func() error {
		err := cmd.Wait()
		stop.Close()
		*observation = readExitObservation(status)
		status.Close()
		return err
	}, nil, nil
}

// SupervisorMain runs outside the profile, with no inherited server secrets.
// The whole job shares a separate process group, including pipeline stages.
func SupervisorMain(args []string) int {
	report := os.NewFile(3, "status")
	watch := os.NewFile(4, "parent")
	if report == nil || watch == nil || len(args) == 0 {
		return 125
	}
	defer report.Close()
	defer watch.Close()
	syscall.CloseOnExec(3)
	syscall.CloseOnExec(4)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		var b [1]byte
		_, _ = watch.Read(b[:])
		cancel()
	}()
	cmd := exec.CommandContext(ctx, sandboxExec, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	err := cmd.Run()
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	return reportExit(report, cmd, err)
}

// These rules follow every grant, including the watcher's state directory.
const credentialDenials = `
(deny file-read* file-write* file-map-executable
 (regex #"/[.](codex|claude|claude[.]json|gemini|developer-id|kube|ssh|aws|gnupg|docker|netrc|npmrc|git-credentials|qoder[^/]*|antigravity[^/]*)(/|$)")
 (regex #"/[.]config/(codex|claude|gemini|op|kube|gh|gcloud|qoder[^/]*|antigravity[^/]*)(/|$)")
 (regex #"/id_(rsa|dsa|ecdsa|ed25519|ecdsa_sk|ed25519_sk|xmss|ed448)$")
 (require-all (regex #"/[.][eE][nN][vV]([.][^/]*)?$")
  (require-not (regex #"/[.]env[.](example|sample|template)$")))
 (require-all (regex #"[.]([pP]8|[pP]12|[pP][fF][xX]|[pP][eE][mM]|[kK][eE][yY]|[mM][oO][bB][iI][lL][eE][pP][rR][oO][vV][iI][sS][iI][oO][nN]|[kK][eE][yY][sS][tT][oO][rR][eE]|[jJ][kK][sS]|[pP][pP][kK])$")
  (require-not (regex #"^(/private)?/etc/ssl/"))
  (require-not (regex #"^(/opt/homebrew|/usr/local)/(etc|opt|Cellar)/(openssl[^/]*|ca-certificates)/"))
  (require-not (regex #"/(site|dist)-packages/certifi/cacert[.]pem$"))
  (require-not (regex #"^(/opt/homebrew|/usr/local|/usr/lib|/Library/Frameworks|/Library/Developer|/System/Library)/.*/certifi/cacert[.]pem$"))))
`
