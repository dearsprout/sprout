//go:build darwin || linux

package host

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

// RunCLI has no command-session records, terminal, or shell. For sign-in,
// status and logout no assistant files are mounted, even read-only.
func RunCLI(ctx context.Context, p cc.CLIProcess) (int, error) {
	if !filepath.IsAbs(p.Program) || !filepath.IsAbs(p.Home) || p.Home == "/" {
		return -1, cc.ErrUnavailable
	}
	if err := workspaceBoundary(ctx, p.Home); err != nil {
		return -1, err
	}
	if p.AssistantHome != "" {
		if !filepath.IsAbs(p.AssistantHome) || inside(p.AssistantHome, p.Home) || inside(p.Home, p.AssistantHome) {
			return -1, cc.ErrUnavailable
		}
		if err := workspaceBoundary(ctx, p.AssistantHome); err != nil {
			return -1, err
		}
	}
	cmd := cliCommand(ctx, p)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = p.Stdin, p.Stdout, p.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return -1, err
	}
	err := cmd.Wait()
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if ctx.Err() != nil {
		return -1, ctx.Err()
	}
	var status *exec.ExitError
	if err != nil && !errors.As(err, &status) || cmd.ProcessState.ExitCode() < 0 {
		return -1, cc.ErrInvocationUnknown
	}
	return cmd.ProcessState.ExitCode(), nil
}
