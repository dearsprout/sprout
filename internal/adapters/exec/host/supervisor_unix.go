//go:build linux || darwin

package host

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
)

func preparePlatformConfig(cfg *Config) error {
	if cfg.Supervisor == "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		cfg.Supervisor = exe
	}
	if !filepath.IsAbs(cfg.Supervisor) {
		return execcontract.ErrInvalid
	}
	resolved, err := filepath.EvalSymlinks(cfg.Supervisor)
	if err != nil {
		return execcontract.ErrUnavailable
	}
	cfg.Supervisor = resolved
	st, err := os.Stat(cfg.Supervisor)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0111 == 0 {
		return execcontract.ErrUnavailable
	}
	return nil
}

func reportExit(report *os.File, cmd *exec.Cmd, err error) int {
	kind, value := uint32(1), uint32(0)
	if cmd.ProcessState == nil {
		kind = 2
	} else {
		status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
		if !ok {
			return 125
		}
		value = uint32(status)
	}
	frame := [12]byte{'S', 'P', 'E', 'X'}
	binary.LittleEndian.PutUint32(frame[4:8], kind)
	binary.LittleEndian.PutUint32(frame[8:], value)
	if _, e := report.Write(frame[:]); e != nil {
		return 125
	}
	if err != nil {
		return 1
	}
	return 0
}

func readExitObservation(reader io.Reader) exitObservation {
	frame := [12]byte{}
	if _, err := io.ReadFull(reader, frame[:]); err != nil {
		return exitObservation{err: err}
	}
	if string(frame[:4]) != "SPEX" || binary.LittleEndian.Uint32(frame[4:8]) != 1 {
		return exitObservation{err: errors.New("missing sandbox shell exit status")}
	}
	status := syscall.WaitStatus(binary.LittleEndian.Uint32(frame[8:]))
	if !status.Exited() && !status.Signaled() {
		return exitObservation{err: errors.New("invalid sandbox shell exit status")}
	}
	dumped := status.CoreDump()
	result := exitObservation{core: &dumped}
	if status.Exited() {
		code := status.ExitStatus()
		result.code = &code
	} else {
		signal := int(status.Signal())
		result.signal = &signal
	}
	return result
}
