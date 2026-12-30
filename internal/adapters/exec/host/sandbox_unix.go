//go:build linux || darwin

package host

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
)

func (cfg Config) commandDir(req hostport.Request) (string, error) {
	paths := workspacefs.Paths{AssistantHome: cfg.AssistantHome, UserHome: cfg.UserHome}
	name, err := paths.HomeRelative(req.Cwd)
	if err != nil {
		return "", execcontract.ErrInvalid
	}
	dir := filepath.Join(cfg.AssistantHome, name)
	actual, err := filepath.EvalSymlinks(dir)
	if err != nil || actual != dir {
		return "", execcontract.ErrInvalid
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return "", execcontract.ErrInvalid
	}
	return dir, nil
}

// A bind mount confines path traversal, but it does not remove pre-existing
// inode aliases. Reject outside hardlinks and host IPC/device entries before
// every launch. Internal hardlinks are safe only when all names are contained.
func workspaceBoundary(ctx context.Context, root string) error {
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil || resolved != filepath.Clean(root) {
		return execcontract.ErrInvalid
	}
	type inode struct{ dev, ino uint64 }
	type links struct{ seen, total uint64 }
	counts := map[inode]links{}
	entries := 0
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		entries++
		if entries > 100000 {
			return execcontract.ErrBusy
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if path == root && !info.IsDir() {
			return execcontract.ErrInvalid
		}
		if info.Mode()&os.ModeSymlink != 0 || info.IsDir() {
			return nil
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%w: workspace contains a host device or IPC endpoint", execcontract.ErrInvalid)
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return execcontract.ErrInvalid
		}
		if st.Nlink > 1 && execcontract.PrivateName(entry.Name()) {
			return execcontract.ErrInvalid
		}
		if st.Nlink > 1 {
			k := inode{uint64(st.Dev), st.Ino}
			n := counts[k]
			n.seen++
			n.total = uint64(st.Nlink)
			counts[k] = n
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, n := range counts {
		if n.seen != n.total {
			return fmt.Errorf("%w: workspace has a hardlink outside its boundary", execcontract.ErrInvalid)
		}
	}
	return nil
}

func lockState(root *os.Root) (*os.File, error) {
	f, err := root.OpenFile("lock", os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err = regularPrivate(f); err == nil {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	}
	if err != nil {
		f.Close()
		return nil, execcontract.ErrBusy
	}
	return f, nil
}
func unlockState(f *os.File) error {
	if f == nil {
		return nil
	}
	return errors.Join(syscall.Flock(int(f.Fd()), syscall.LOCK_UN), f.Close())
}
func regularPrivate(f *os.File) error {
	info, e := f.Stat()
	if e != nil {
		return e
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || st.Nlink != 1 || info.Mode().Perm()&0077 != 0 {
		return execcontract.ErrInvalid
	}
	return nil
}
func safeRead(root *os.Root, name string) (*os.File, error) {
	f, e := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if e != nil {
		return nil, e
	}
	if e = regularPrivate(f); e != nil {
		f.Close()
		return nil, e
	}
	return f, nil
}
func syncRoot(root *os.Root) error {
	f, e := root.Open(".")
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}
func signalName(n int) string { return syscall.Signal(n).String() }

func shellEnvironment(cfg Config) []string {
	return []string{"HOME=" + cfg.UserHome, "PATH=/usr/bin:/bin:/usr/sbin:/sbin:/opt/homebrew/bin", "LANG=en_US.UTF-8"}
}
