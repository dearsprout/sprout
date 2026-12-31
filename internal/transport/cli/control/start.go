package control

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

func StartLocked(ctx context.Context, host Host, cfg Instance) (Status, error) {
	status, err := host.Probe(ctx, cfg.Home)
	if !errors.Is(err, ErrStopped) {
		return status, err
	}

	var managed bool
	if host.StartManaged != nil {
		managed, err = host.StartManaged(ctx, cfg.Home)
	}
	if err != nil {
		return Status{}, err
	}
	var cmd *exec.Cmd
	var exit chan error
	if !managed {
		executable := cfg.Executable
		if executable == "" {
			executable, err = os.Executable()
		}
		if err != nil {
			return Status{}, fmt.Errorf("find Sprout executable: %w", err)
		}
		logfile, err := host.OpenLog(cfg.Home)
		if err != nil {
			return Status{}, fmt.Errorf("open daemon log: %w", err)
		}
		cmd = DaemonCommand(executable, cfg)
		cmd.Stdout, cmd.Stderr = logfile, logfile
		err = cmd.Start()
		_ = logfile.Close()
		if err != nil {
			return Status{}, fmt.Errorf("start Sprout: %w", err)
		}
		exit = make(chan error, 1)
		go func() { exit <- cmd.Wait() }()

	}
	var exitErr error
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		status, err := host.Probe(ctx, cfg.Home)
		var timeout net.Error
		transient := errors.Is(err, ErrStopped) || errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET) || (errors.As(err, &timeout) && timeout.Timeout())
		if err == nil || (!transient && ctx.Err() == nil) {
			return status, err
		}
		if exitErr != nil && ctx.Err() == nil {
			// A foreground run may have acquired the lock before our child.
			active, err := host.Active(cfg.Home)
			if err != nil {
				return Status{}, fmt.Errorf("check daemon lock: %w", err)
			}
			if !active {
				return Status{}, fmt.Errorf("Sprout exited, see %s: %w", filepath.Join(cfg.Home, host.LogFile), exitErr)
			}
		}
		select {
		case <-ctx.Done():
			if cmd != nil {
				_ = cmd.Process.Signal(syscall.SIGTERM)
			}
			return Status{}, fmt.Errorf("wait for Sprout readiness, see %s: %w", filepath.Join(cfg.Home, host.LogFile), ctx.Err())
		case exitErr = <-exit:
			exit = nil
			if exitErr == nil {
				exitErr = errors.New("process exited before becoming ready")
			}
		case <-ticker.C:
		}
	}
}

func DaemonCommand(executable string, cfg Instance) *exec.Cmd {
	args := []string{"--home", cfg.Home}
	if cfg.ConfigPath != "" {
		if _, err := os.Stat(cfg.ConfigPath); err == nil {
			args = append(args, "--config", cfg.ConfigPath)
		}
	}
	args = append(args, "run")
	cmd := exec.Command(executable, args...)
	// The caller may remove its build directory as soon as restart returns.
	cmd.Dir = cfg.Home
	cmd.Env = cmd.Environ()
	for key, value := range cfg.Overrides {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd
}
