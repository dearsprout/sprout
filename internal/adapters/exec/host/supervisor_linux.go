//go:build linux

package host

import (
	"golang.org/x/sys/unix"
	"os"
	"os/exec"
	"syscall"
)

// SupervisorMain is a small trusted launcher, not a model tool. FD3 is a
// write-only status pipe installed by the outside host. It is CLOEXEC before
// the shell starts. Nondumpable prevents same-uid payloads opening /proc/$PPID/fd
// or ptracing the supervisor to forge a status. Killing it yields unknown.
func SupervisorMain(args []string) int {
	if len(args) < 2 {
		return 125
	}
	fd := 3
	unix.CloseOnExec(fd)
	report := os.NewFile(uintptr(fd), "private-exit-status")
	if report == nil {
		return 125
	}
	defer report.Close()
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return 125
	}
	var cmd *exec.Cmd
	switch args[0] {
	case "argv":
		cmd = exec.Command(args[1], args[2:]...)
	case "pipe", "pty":
		if len(args) != 2 {
			return 125
		}
		cmd = exec.Command("/bin/sh", "-c", args[1])
	default:
		return 125
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if args[0] == "pty" {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	}
	err := cmd.Run()
	return reportExit(report, cmd, err)
}
