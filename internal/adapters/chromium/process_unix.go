//go:build darwin || linux

package chromium

import (
	"errors"
	"os/exec"
	"syscall"
)

func isolateProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func processGroupAlive(group int) bool {
	if group < 2 {
		return false
	}
	// Signal 0 only probes the group. A reused group is treated as live.
	err := syscall.Kill(-group, 0)
	return !errors.Is(err, syscall.ESRCH)
}

func killProcess(cmd *exec.Cmd) {
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
