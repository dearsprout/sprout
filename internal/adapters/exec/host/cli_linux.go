package host

import (
	"context"
	"os"
	"os/exec"
	"strings"

	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

func cliCommand(ctx context.Context, p cc.CLIProcess) *exec.Cmd {
	// Only bind the selected program, runtime libraries and public network
	// configuration. The PID namespace also contains any detached children.
	args := []string{"--unshare-all", "--share-net", "--die-with-parent", "--new-session", "--cap-drop", "ALL", "--clearenv"}
	for _, name := range []string{"/usr/lib", "/usr/lib64", "/lib", "/lib64", "/etc/ld.so.cache", "/etc/ssl/certs", "/etc/pki/tls/certs", "/usr/share/ca-certificates", "/usr/share/zoneinfo", "/etc/hosts", "/etc/resolv.conf", "/etc/nsswitch.conf"} {
		if _, err := os.Stat(name); err == nil {
			args = append(args, "--ro-bind", name, name)
		}
	}
	args = append(args, "--proc", "/proc", "--dev", "/dev", "--ro-bind", p.Program, p.Program, "--bind", p.Home, p.Home)
	if p.AssistantHome != "" {
		args = append(args, "--ro-bind", p.AssistantHome, p.AssistantHome)
	}
	for _, kv := range p.Env {
		k, v, _ := strings.Cut(kv, "=")
		args = append(args, "--setenv", k, v)
	}
	// Writes outside the home must fail instead of landing in the discarded root.
	args = append(args, "--remount-ro", "/", "--chdir", p.Home, "--", p.Program)
	cmd := exec.CommandContext(ctx, "/usr/bin/bwrap", append(args, p.Argv...)...)
	cmd.Dir, cmd.Env = "/", []string{}
	return cmd
}
