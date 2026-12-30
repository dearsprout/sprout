//go:build !darwin && !linux

package chromium

import (
	"os/exec"
)

func isolateProcess(*exec.Cmd) {}

func processGroupAlive(group int) bool { return group >= 2 }

func killProcess(cmd *exec.Cmd) {
	_ = cmd.Process.Kill()
}
