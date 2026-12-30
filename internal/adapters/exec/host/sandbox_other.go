//go:build !linux && !darwin

package host

import cc "github.com/dearsprout/sprout/internal/capabilities/connector"
import hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"

import (
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
)

import (
	"context"
	"io"
	"os"
	"os/exec"
)

func (Config) commandDir(hostport.Request) (string, error) { return "", execcontract.ErrUnavailable }
func probe(context.Context, Config) error                  { return execcontract.ErrUnavailable }
func launch(context.Context, Config, hostport.Request, *processGroup, io.Writer, io.Writer, *exitObservation) (*exec.Cmd, *os.File, func() error, func() error, error) {
	return nil, nil, nil, nil, execcontract.ErrUnavailable
}
func lockState(*os.Root) (*os.File, error)        { return nil, execcontract.ErrUnavailable }
func unlockState(*os.File) error                  { return nil }
func safeRead(*os.Root, string) (*os.File, error) { return nil, execcontract.ErrUnavailable }
func syncRoot(*os.Root) error                     { return execcontract.ErrUnavailable }

func signalName(int) string { return "" }

func RunCLI(context.Context, cc.CLIProcess) (int, error) { return -1, cc.ErrUnavailable }
