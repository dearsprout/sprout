//go:build linux

package host

import (
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"os/exec"
	"time"
)

// startTerminal uses a newly allocated UNIX98 PTY. The service's own terminal
// is never inherited. Both terminal output streams share the master, as they
// do in the actual terminal, rather than pretending to remain separable.
func startTerminal(cmd *exec.Cmd, stdout io.Writer) (*exec.Cmd, *os.File, func() error, func() error, error) {
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	master := os.NewFile(uintptr(fd), "exec-terminal")
	fail := func(e error) (*exec.Cmd, *os.File, func() error, func() error, error) {
		master.Close()
		return nil, nil, nil, nil, e
	}
	if err = unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		return fail(err)
	}
	number, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		return fail(err)
	}
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		return fail(err)
	}
	if err = unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 80}); err != nil {
		slave.Close()
		return fail(err)
	}
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	wait, err := startOwned(cmd)
	if err != nil {
		slave.Close()
		return fail(err)
	}
	slave.Close()
	done := make(chan error, 1)
	go func() {
		_, e := io.Copy(stdout, master)
		if errors.Is(e, unix.EIO) {
			e = nil
		}
		done <- e
	}()
	drain := func() error {
		timer := time.NewTimer(time.Second)
		defer timer.Stop()
		select {
		case e := <-done:
			return e
		case <-timer.C:
			_ = master.Close()
			<-done
			return errors.New("terminal output did not close after process exit")
		}
	}
	return cmd, master, wait, drain, nil
}
