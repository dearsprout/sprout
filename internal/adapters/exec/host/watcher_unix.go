//go:build darwin || linux

package host

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"github.com/dearsprout/sprout/internal/shared/redact"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	files "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"golang.org/x/sys/unix"
)

const scriptLimit = 64 << 10
const stateLimit = 16 << 20

var errState = errors.New("监听状态只支持普通文件和目录，最多 4096 项、16 MiB")

// Pin each component independently. A concurrent rename cannot substitute a link.
func (m *Manager) ReadScript(path string) (string, error) {
	cfg := m.cfg
	rel, err := (files.Paths{AssistantHome: cfg.AssistantHome, UserHome: cfg.UserHome}).HomeRelative(path)
	if err != nil || rel == "." {
		return "", execcontract.ErrInvalid
	}
	fd, err := unix.Open(cfg.AssistantHome, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", err
	}
	parent := ""
	for part := range strings.SplitSeq(rel, "/") {
		if execcontract.PrivateName(part) || execcontract.LoginName(part) || execcontract.LoginName(filepath.Join(parent, part)) {
			unix.Close(fd)
			return "", execcontract.ErrInvalid
		}
		parent = part
		next, err := unix.Openat(fd, part, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		unix.Close(fd)
		if err != nil {
			return "", execcontract.ErrInvalid
		}
		fd = next
	}
	f := os.NewFile(uintptr(fd), rel)
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Sys().(*syscall.Stat_t).Nlink != 1 {
		return "", execcontract.ErrInvalid
	}
	b, err := io.ReadAll(io.LimitReader(f, scriptLimit+1))
	if err != nil || len(b) == 0 || len(b) > scriptLimit || !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return "", execcontract.ErrInvalid
	}
	return string(b), nil
}

func restoreWatcherState(dir string, raw []byte) error {
	if len(raw) > stateLimit {
		return errState
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	reader := tar.NewReader(bytes.NewReader(raw))
	for {
		h, err := reader.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil || !fs.ValidPath(h.Name) || h.Name == "." || h.Size > stateLimit {
			return errState
		}
		switch h.Typeflag {
		case tar.TypeDir:
			err = root.Mkdir(h.Name, 0700)
		case tar.TypeReg:
			f, e := root.OpenFile(h.Name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if e != nil {
				return e
			}
			_, err = io.CopyN(f, reader, h.Size)
			err = errors.Join(err, f.Close())
		default:
			return errState
		}
		if err != nil {
			return err
		}
	}
}

func captureWatcherState(ctx context.Context, dir string) ([]byte, error) {
	var buf bytes.Buffer
	writer := tar.NewWriter(&buf)
	count := 0
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if path == dir {
			return nil
		}
		count++
		name, err := filepath.Rel(dir, path)
		if err != nil || !fs.ValidPath(name) || count > 4096 {
			return errState
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		h := &tar.Header{Name: name, Mode: 0600, Typeflag: tar.TypeReg}
		if e.IsDir() {
			h.Typeflag = tar.TypeDir
			h.Mode = 0700
		} else if !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 || info.Size() > int64(stateLimit-buf.Len()) {
			return errState
		} else {
			h.Size = info.Size()
		}
		if err := writer.WriteHeader(h); err != nil {
			return err
		}
		if !e.IsDir() {
			f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
			if err != nil {
				return err
			}
			defer f.Close()
			if _, err = io.CopyN(writer, f, h.Size); err != nil {
				return err
			}
		}
		if buf.Len() > stateLimit {
			return errState
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil || buf.Len() > stateLimit {
		return nil, errState
	}
	return buf.Bytes(), nil
}

type watcherOutput struct {
	buf      bytes.Buffer
	cancel   context.CancelFunc
	exceeded bool
}

func (o *watcherOutput) Write(b []byte) (int, error) {
	n := min(len(b), scriptLimit-o.buf.Len())
	o.buf.Write(b[:n])
	if n < len(b) {
		o.exceeded = true
		o.cancel()
	}
	return len(b), nil
}

// Preserve the supervisor and its group cancellation, without consuming a
// foreground command slot or accepting model-provided environment variables.
func (m *Manager) RunScript(ctx context.Context, w data.Watcher, previous []byte) (out data.ScriptOutput, err error) {
	if !w.Authorized() || len(w.Script) > scriptLimit {
		return out, execcontract.ErrInvalid
	}
	cfg := m.cfg
	cfg.watcherDir, err = os.MkdirTemp(cfg.StateDir, "watcher-")
	if err != nil {
		return out, err
	}
	defer os.RemoveAll(cfg.watcherDir)
	dir := filepath.Join(cfg.watcherDir, "state")
	if err = os.Mkdir(dir, 0700); err != nil {
		return out, err
	}
	if err = restoreWatcherState(dir, previous); err != nil {
		return out, err
	}
	if err = os.WriteFile(filepath.Join(cfg.watcherDir, "check"), []byte(w.Script), 0500); err != nil {
		return out, err
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	stdout, stderr := &watcherOutput{cancel: cancel}, &watcherOutput{cancel: cancel}
	req := hostport.Request{Cwd: cfg.AssistantHome, Prepared: &execcontract.Command{Raw: `exec "$WATCHER_STATE_DIR/../check"`}}
	var exit exitObservation
	_, in, wait, _, err := launch(run, cfg, req, nil, stdout, stderr, &exit)
	if err != nil {
		return out, err
	}
	in.Close()
	err = wait()
	out.ExitCode = exit.code
	out.Stdout = stdout.buf.Bytes()
	safe := redact.Explicit(stderr.buf.String())
	out.Stderr = strings.ToValidUTF8(safe[:min(len(safe), 4096)], "�")
	if stdout.exceeded || stderr.exceeded {
		return out, errors.New("监听脚本输出超过 64 KiB")
	}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if err != nil || exit.code == nil || *exit.code != 0 {
		return out, errors.New("监听脚本未正常退出")
	}
	out.State, err = captureWatcherState(ctx, dir)
	return out, err
}
