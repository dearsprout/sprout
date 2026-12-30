// Package procgroup isolates a child and terminates its descendants as a unit.
package procgroup

import (
	"os/exec"
	"syscall"
)

func Isolate(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
func Kill(pid int) {
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}
