package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	releaseinfo "github.com/dearsprout/sprout/internal/bootstrap/release"
	"github.com/dearsprout/sprout/internal/transport/cli/control"
)

const (
	DaemonLock  = "daemon.lock"
	startupLock = "start.lock"
	controlSock = "control.sock"
	LogFile     = "daemon.log"
)

var (
	ErrBusy = errors.New("sprout is already running")
)

func EnsureHome(home string) error {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return fmt.Errorf("create Sprout home: %w", err)
	}
	return ValidateHome(home)
}

func ValidateHome(home string) error {
	info, err := os.Lstat(home)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || info.Mode().Perm()&0o077 != 0 || !ok || int(stat.Uid) != os.Geteuid() {
		return errors.New("SPROUT_HOME must be a private directory owned by the current user (mode 0700)")
	}
	return nil
}

func Lock(home, name string) (func(), error) {
	fd, err := os.OpenFile(filepath.Join(home, name), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(fd.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = fd.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrBusy
		}
		return nil, err
	}
	return func() { _ = fd.Close() }, nil
}

func WaitLock(ctx context.Context, home, name string) (func(), error) {
	ticker := time.NewTicker(75 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		unlock, err := Lock(home, name)
		if !errors.Is(err, ErrBusy) {
			return unlock, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

func LockStartup(ctx context.Context, home string) (func(), error) {
	if err := EnsureHome(home); err != nil {
		return nil, err
	}
	return WaitLock(ctx, home, startupLock)
}

// Active reports whether an instance holds the daemon lock, including startup.
func Active(home string) (bool, error) {
	unlock, err := Lock(home, DaemonLock)
	if errors.Is(err, ErrBusy) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	unlock()
	return false, nil
}

func OpenLog(home string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(home, LogFile), os.O_APPEND|os.O_WRONLY|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil {
		st, ok := info.Sys().(*syscall.Stat_t)
		if !info.Mode().IsRegular() || !ok || st.Nlink != 1 || int(st.Uid) != os.Geteuid() {
			err = os.ErrPermission
		} else if info.Mode().Perm() != 0o600 {
			err = f.Chmod(0o600)
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func ListenControl(home string) (*net.UnixListener, error) {
	path := filepath.Join(home, controlSock)
	info, err := os.Lstat(path)
	switch {
	case err == nil && info.Mode()&os.ModeSocket != 0:
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("remove old control socket: %w", err)
		}
	case err == nil:
		return nil, errors.New("control socket path is occupied by another file")
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("listen on control socket: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = l.Close()
		return nil, fmt.Errorf("restrict control socket: %w", err)
	}
	return l, nil
}

func Request(ctx context.Context, home, method, path string, dst any) error {
	if err := ValidateHome(home); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return control.ErrStopped
		}
		return err
	}
	t := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var dialer net.Dialer
		return dialer.DialContext(ctx, "unix", filepath.Join(home, controlSock))
	}}
	defer t.CloseIdleConnections()
	timeout := time.Second
	if method == http.MethodPost && path != "/stop" {
		timeout = 30 * time.Second
	}
	c := &http.Client{Transport: t, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	req, err := http.NewRequestWithContext(ctx, method, "http://sprout"+path, nil)
	if err != nil {
		return err
	}
	res, err := c.Do(req)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
			return control.ErrStopped
		}
		return fmt.Errorf("contact daemon: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("daemon returned HTTP %d", res.StatusCode)
	}
	if dst != nil {
		if err := json.NewDecoder(res.Body).Decode(dst); err != nil {
			return fmt.Errorf("decode daemon status: %w", err)
		}
	}
	return nil
}

func Probe(ctx context.Context, home string) (control.Status, error) {
	var status control.Status
	if err := Request(ctx, home, http.MethodGet, "/status", &status); err != nil {
		return control.Status{}, err
	}
	if status.Name != "sprout" || !status.Ready || status.PID < 1 || status.URL == "" {
		return control.Status{}, errors.New("invalid Sprout process status")
	}
	return status, nil
}

func Stop(ctx context.Context, home string) error {
	unlockStart, err := LockStartup(ctx, home)
	if err != nil {
		return err
	}
	defer unlockStart()
	return StopLocked(ctx, home)
}

// StopLocked requires the caller to hold LockStartup across a restart.
func StopLocked(ctx context.Context, home string) error {
	m := UserManager(home)
	if owned, _ := m.Owned(); owned && m.platform == "linux" {
		if err := m.check(ctx); err != nil {
			return err
		}
		if err := m.system(ctx, "stop", unitName); err != nil {
			return err
		}
	}
	return stopLocal(ctx, home)
}

func stopLocal(ctx context.Context, home string) error {
	ticker := time.NewTicker(75 * time.Millisecond)
	defer ticker.Stop()
	for {
		err := Request(ctx, home, http.MethodPost, "/stop", nil)
		if err == nil {
			unlock, err := WaitLock(ctx, home, DaemonLock)
			if err == nil {
				unlock()
			}
			return err
		}
		if !errors.Is(err, control.ErrStopped) {
			return err
		}
		unlock, err := Lock(home, DaemonLock)
		if err == nil {
			unlock()
			return nil
		}
		if !errors.Is(err, ErrBusy) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// Host provides the lifecycle operations shared by CLI startup, autostart and upgrades.
func Host() control.Host {
	return control.Host{StartManaged: StartManaged, LogFile: LogFile, Probe: Probe, Stop: Stop, StopLocked: StopLocked, LockStartup: LockStartup, Active: Active, OpenLog: OpenLog, BuildInfo: releaseinfo.BuildInfo}
}
