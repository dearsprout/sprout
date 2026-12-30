// Package artifactfiles stores immutable originals under the assistant home.
package artifactfiles

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"sync"
	"time"

	artifacts "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	"golang.org/x/sys/unix"
)

type Store struct {
	home     string
	verified sync.Map
}

func New(home string) *Store { return &Store{home: home} }

// Walk from the trusted home, rejecting links even between directory opens.
// Hold the directory descriptor through publication, removal or lookup.
func (s *Store) directory(create bool) (*os.File, error) {
	const flags = unix.O_CLOEXEC | unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_DIRECTORY
	fd, err := unix.Open(s.home, flags, 0)
	if err != nil {
		return nil, err
	}
	for _, part := range []string{"workspace", "artifacts"} {
		if create {
			if err = unix.Mkdirat(fd, part, 0700); err != nil && !errors.Is(err, unix.EEXIST) {
				unix.Close(fd)
				return nil, err
			}
		}
		next, err := unix.Openat(fd, part, flags, 0)
		unix.Close(fd)
		if err != nil {
			return nil, err
		}
		fd = next
	}
	return os.NewFile(uintptr(fd), "artifacts"), nil
}

var extensions = map[string]string{
	"image/png": "png", "image/jpeg": "jpg", "image/webp": "webp", "image/gif": "gif", "image/svg+xml": "svg",
	"audio/mpeg": "mp3", "audio/mp4": "m4a", "audio/wav": "wav", "video/mp4": "mp4",
	"text/plain": "txt", "text/html": "html", "application/pdf": "pdf", "application/zip": "zip", "application/gzip": "gz",
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":         "xlsx",
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document":   "docx",
	"application/vnd.openxmlformats-officedocument.presentationml.presentation": "pptx",
	"application/json": "json", "application/octet-stream": "bin",
}

func filename(kind string, sum []byte) string {
	ext := extensions[kind]
	if ext == "" {
		ext = "bin"
	}
	return hex.EncodeToString(sum) + "." + ext
}

func (s *Store) Put(kind string, body []byte) ([]byte, error) {
	sum := sha256.Sum256(body)
	dir, err := s.directory(true)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	name := filename(kind, sum[:])
	if f, err := s.open(dir, name, sum[:], len(body)); err == nil {
		f.Close()
		return sum[:], nil
	} else if !errors.Is(err, unix.ENOENT) {
		return nil, fmt.Errorf("校验已有产物 %s: %w", name, err)
	}
	if err := publish(dir, name, body); err != nil {
		return nil, err
	}
	// Reopen the committed file and verify the bytes before issuing an index key.
	f, err := s.open(dir, name, sum[:], len(body))
	if err != nil {
		return nil, err
	}
	f.Close()
	return sum[:], nil
}

func publish(dir *os.File, name string, body []byte) error {
	d := int(dir.Fd())
	tmp := "." + name + "." + rand.Text() + ".tmp"
	fd, err := unix.Openat(d, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), tmp)
	defer unix.Unlinkat(d, tmp, 0)
	_, err = f.Write(body)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = unix.Renameat(d, tmp, d, name); err != nil {
		return err
	}
	return dir.Sync()
}

func (s *Store) Open(kind string, sum []byte, size int) (io.ReadSeekCloser, error) {
	if len(sum) != sha256.Size {
		return nil, artifacts.ErrFileMissing
	}
	dir, err := s.directory(false)
	if err != nil {
		return nil, artifacts.ErrFileMissing
	}
	defer dir.Close()
	f, err := s.open(dir, filename(kind, sum), sum, size)
	if err != nil {
		return nil, artifacts.ErrFileMissing
	}
	return f, nil
}

type stamp struct {
	dev, ino uint64
	changed  unix.Timespec
}

func (s *Store) open(dir *os.File, name string, sum []byte, size int) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), name)
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Size != int64(size) || st.Nlink != 1 {
		f.Close()
		return nil, artifacts.ErrFileMissing
	}
	key := stamp{uint64(st.Dev), uint64(st.Ino), st.Ctim}
	if old, _ := s.verified.Load(name); old != key {
		h := sha256.New()
		if _, err := io.Copy(h, io.NewSectionReader(f, 0, int64(size))); err != nil || !bytes.Equal(h.Sum(nil), sum) {
			f.Close()
			return nil, artifacts.ErrFileMissing
		}
		s.verified.Store(name, key)
	}
	return f, nil
}

func (s *Store) Remove(kind string, sum []byte) error {
	dir, err := s.directory(false)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	return s.remove(dir, filename(kind, sum))
}

func (s *Store) remove(dir *os.File, name string) error {
	s.verified.Delete(name)
	err := unix.Unlinkat(int(dir.Fd()), name, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	return err
}

var storedName = regexp.MustCompile(`^[0-9a-f]{64}\.[a-z0-9]+$`)

func (s *Store) Sweep(live func([]byte) (bool, error)) error {
	dir, err := s.directory(false)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return err
	}
	cutoff := time.Now().Add(-24 * time.Hour)
	for _, name := range names {
		if !storedName.MatchString(name) {
			continue
		}
		var st unix.Stat_t
		if unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || !time.Unix(st.Mtim.Sec, st.Mtim.Nsec).Before(cutoff) {
			continue
		}
		sum, _ := hex.DecodeString(name[:64])
		found, err := live(sum)
		if err != nil {
			return err
		}
		if !found {
			if err = s.remove(dir, name); err != nil {
				return err
			}
		}
	}
	return nil
}
