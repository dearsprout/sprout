//go:build linux

package host

import (
	"os/exec"
	"runtime"
)

// startOwned holds the Linux creating thread until Wait completes. PDEATHSIG
// follows that thread, not merely the Go service's process: returning Start to
// an arbitrary request goroutine could otherwise kill healthy background work
// when Go retires its thread. The goroutine is bounded by MaxRunning and the
// command context; startup failure and process termination both release it.
func startOwned(cmd *exec.Cmd) (func() error, error) {
	started := make(chan error, 1)
	finished := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		err := cmd.Start()
		started <- err
		if err != nil {
			return
		}
		finished <- cmd.Wait()
	}()
	if err := <-started; err != nil {
		return nil, err
	}
	return func() error { return <-finished }, nil
}
