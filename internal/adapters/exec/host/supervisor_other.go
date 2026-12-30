//go:build !linux && !darwin

package host

import (
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
)

func preparePlatformConfig(*Config) error { return execcontract.ErrUnavailable }
func SupervisorMain([]string) int         { return 125 }
