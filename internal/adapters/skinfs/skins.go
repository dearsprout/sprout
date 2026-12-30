// Package skinfs confines package reads and staged replacements to one root.
package skinfs

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"

	"github.com/google/uuid"
)

// Directory is rooted at the extension level, e.g. an instance's home with
// Prefix "extensions/skins". Reopen on each read to see directory swaps.
type Directory struct {
	Base, Prefix string
}

func (d Directory) root(create bool) (*os.Root, error) {
	if !fs.ValidPath(d.Prefix) {
		return nil, fs.ErrInvalid
	}
	root, err := os.OpenRoot(d.Base)
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(d.Prefix, "/") {
		if create {
			if err := root.Mkdir(part, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
				root.Close()
				return nil, err
			}
		}
		info, err := root.Lstat(part)
		if err != nil || !info.IsDir() {
			root.Close()
			return nil, errors.Join(fs.ErrInvalid, err)
		}
		child, err := root.OpenRoot(part)
		root.Close()
		if err != nil {
			return nil, err
		}
		root = child
	}
	return root, nil
}

func (d Directory) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) || strings.Contains(name, "\\") {
		return nil, fs.ErrInvalid
	}
	root, err := d.root(false)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	p := ""
	for _, part := range strings.Split(name, "/") {
		p = path.Join(p, part)
		info, err := root.Lstat(p)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return nil, fs.ErrInvalid
		}
	}
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.IsDir() && !info.Mode().IsRegular() {
		file.Close()
		return nil, errors.Join(fs.ErrInvalid, err)
	}
	return file, nil
}

// Install keeps the old directory until the in-memory catalog has been
// published. All renames stay on the same filesystem.
func (d Directory) Install(id string, files map[string][]byte, publish func() error) error {
	if !fs.ValidPath(id) || id == "." || strings.ContainsAny(id, "/\\") {
		return fs.ErrInvalid
	}
	root, err := d.root(true)
	if err != nil {
		return err
	}
	defer root.Close()
	stage := ".stage-" + uuid.NewString()
	backup := ".previous-" + uuid.NewString()
	if err = root.Mkdir(stage, 0700); err != nil {
		return err
	}
	defer root.RemoveAll(stage)
	for key, data := range files {
		if !fs.ValidPath(key) || strings.Contains(key, "\\") {
			return fs.ErrInvalid
		}
		target := path.Join(stage, key)
		if err = root.MkdirAll(path.Dir(target), 0700); err != nil {
			return err
		}
		if err = root.WriteFile(target, data, 0600); err != nil {
			return err
		}
	}
	info, err := root.Lstat(id)
	replace := err == nil
	if replace {
		if !info.IsDir() {
			return fs.ErrInvalid
		}
		if err = root.Rename(id, backup); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err = root.Rename(stage, id); err == nil {
		if err = publish(); err != nil {
			err = errors.Join(err, root.Rename(id, stage))
		}
	}
	if replace {
		if err != nil {
			return errors.Join(err, root.Rename(backup, id))
		}
		_ = root.RemoveAll(backup)
	}
	return err
}
