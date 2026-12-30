package acp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/dearsprout/sprout/internal/runtime/engine/external"
)

// One opaque handle owns an entire private CLI home. Keep the remote ID as
// data, never interpret it as a path, index or glob. The workspace path must
// stay stable across process restarts.
var handle = regexp.MustCompile(`^[A-Z2-7]{26}$`)

func (d Driver) root(model string, create bool) (string, error) {
	if !filepath.IsAbs(d.Home) || d.Home != filepath.Clean(d.Home) || d.Home == "/" {
		return "", external.Other
	}
	user, err := os.UserHomeDir()
	if err != nil {
		return "", external.Other
	}
	// Resolve ancestors above runtimes/ as well. On macOS /var and /tmp
	// may themselves be symlinks, so compare canonical paths.
	ancestor := filepath.Dir(filepath.Dir(d.Home))
	real, err := filepath.EvalSymlinks(ancestor)
	if err != nil {
		return "", external.Other
	}
	resolved := filepath.Join(real, filepath.Base(filepath.Dir(d.Home)), filepath.Base(d.Home))
	for _, name := range []string{".qoder", ".gemini"} {
		source := filepath.Join(user, name)
		if target, e := filepath.EvalSymlinks(source); e == nil {
			source = target
		}
		if rel, _ := filepath.Rel(source, resolved); filepath.IsLocal(rel) {
			return "", external.Other
		}
	}
	hash := sha256.Sum256([]byte(model))
	root := filepath.Join(d.Home, string(d.Profile)+"-"+hex.EncodeToString(hash[:]))
	for _, dir := range []string{filepath.Dir(d.Home), d.Home, root} {
		if create {
			if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
				return "", external.Other
			}
		}
		info, e := os.Lstat(dir)
		if os.IsNotExist(e) {
			return "", external.ErrThreadMissing
		}
		if e != nil || !info.IsDir() || dir != filepath.Dir(d.Home) && info.Mode().Perm()&0077 != 0 {
			return "", external.Other
		}
	}
	return root, nil
}

func (d Driver) prepare(s external.ThreadSpec) (home, id, remote string, err error) {
	id = s.ThreadID
	if id != "" && !handle.MatchString(id) {
		return "", "", "", external.ErrThreadMissing
	}
	root, err := d.root(s.Model, id == "")
	if err != nil {
		return "", "", "", err
	}
	if id == "" {
		id = rand.Text()
		home = filepath.Join(root, id)
		if os.Mkdir(home, 0700) != nil {
			return "", "", "", external.Other
		}
	} else {
		home = filepath.Join(root, id)
		dir, e := os.Lstat(home)
		if os.IsNotExist(e) {
			return "", "", "", external.ErrThreadMissing
		}
		if e != nil || !dir.IsDir() || dir.Mode().Perm()&0077 != 0 {
			return "", "", "", external.Other
		}
		f := filepath.Join(home, "remote")
		info, e := os.Lstat(f)
		if e != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
			return "", "", "", external.Other
		}
		b, e := os.ReadFile(f)
		if e != nil || len(b) == 0 {
			return "", "", "", external.Other
		}
		remote = string(b)
	}
	return home, id, remote, nil
}

func privateDir(root, rel string) (string, error) {
	for _, part := range strings.Split(rel, "/") {
		root = filepath.Join(root, part)
		if err := os.Mkdir(root, 0700); err != nil && !os.IsExist(err) {
			return "", external.Other
		}
		if info, err := os.Lstat(root); err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return "", external.Other
		}
	}
	return root, nil
}

func (d Driver) Delete(ctx context.Context, model, id string) error {
	if model == "" || !handle.MatchString(id) || !d.valid() {
		return external.Other
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := d.root(model, false)
	if errors.Is(err, external.ErrThreadMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return external.Other
	}
	defer r.Close()
	info, err := r.Lstat(id)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || !info.IsDir() {
		return external.Other
	}
	return r.RemoveAll(id)
}

// link is idempotent and never replaces anything already at path.
func link(source, path string) error {
	if os.Symlink(source, path) != nil {
		if dst, err := os.Readlink(path); err != nil || dst != source {
			return external.Other
		}
	}
	return nil
}

func writeNew(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(b); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
