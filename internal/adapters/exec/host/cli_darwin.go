package host

import (
	"context"
	"os/exec"
	"path/filepath"
	"strconv"

	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

// Start with the fixed-program profile. No broad file reads, keychain
// services, Apple events or arbitrary executable helpers.
func cliCommand(ctx context.Context, p cc.CLIProcess) *exec.Cmd {
	profile := baseSeatbelt + networkServices + `
(allow process-fork)
(allow file-write-data (literal "/dev/null"))
(allow signal (target same-sandbox))
(allow network-outbound (remote ip) (literal "/private/var/run/mDNSResponder"))
(allow file-read* file-write* (subpath (param "HOME")))
; Host names resolve through a local socket reached by way of /var.
(allow file-read-metadata (literal "/etc") (literal "/var"))
(allow file-read* (literal "/dev/null") (literal "/dev/random") (literal "/dev/urandom")
 (literal "/private/etc/hosts") (literal "/private/etc/resolv.conf") (literal "/private/var/run/resolv.conf")
 (subpath "/private/etc/ssl") (subpath "/usr/share/zoneinfo"))
(allow mach-lookup (global-name "com.apple.trustd.agent") (global-name "com.apple.trustd"))
`
	args := []string{"-D", "PROGRAM=" + p.Program, "-D", "HOME=" + p.Home}
	// Certificate checks look up the program's bundle, which needs the
	// attributes, not the contents, of the directories above it.
	for dir := filepath.Dir(p.Program); dir != "/"; dir = filepath.Dir(dir) {
		key := "PARENT_" + strconv.Itoa(len(args))
		args = append(args, "-D", key+"="+dir)
		profile += "(allow file-read-metadata (literal (param \"" + key + "\")))\n"
	}
	if p.AssistantHome != "" {
		args = append(args, "-D", "ASSISTANT="+p.AssistantHome)
		profile += assistantRead
	}
	args = append(args, "-p", profile, p.Program)
	cmd := exec.CommandContext(ctx, sandboxExec, append(args, p.Argv...)...)
	cmd.Env, cmd.Dir = p.Env, p.Home
	return cmd
}
