package resources

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// Root confinement and nonblocking opens cover different hazards: a path can
// remain inside its root yet be replaced with a FIFO after a caller's Stat.
// Validate the actual opened descriptor before any read, including main text.
type skillRootFS struct{ root *os.Root }

func (s skillRootFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, fs.ErrInvalid
	}
	f, err := s.root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || (!info.Mode().IsRegular() && !info.IsDir()) {
		_ = f.Close()
		return nil, errors.Join(fs.ErrInvalid, err)
	}
	return f, nil
}

type Reader struct{}

func (Reader) OpenRoot(directory, child string) (fs.FS, func(), error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, nil, err
	}
	if child != "" {
		sub, err := root.OpenRoot(child)
		root.Close()
		if err != nil {
			return nil, nil, err
		}
		root = sub
	}
	return skillRootFS{root}, func() { root.Close() }, nil
}

// Directory opens a fresh root for every read, including after a directory rename.
type Directory string

func (d Directory) Open(name string) (fs.File, error) {
	src, release, err := (Reader{}).OpenRoot(string(d), "")
	if err != nil {
		return nil, err
	}
	defer release()
	return src.Open(name)
}
