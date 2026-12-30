package stickers

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/dearsprout/sprout/internal/shared/record"
)

var fileName = regexp.MustCompile("^[0-9a-f]{64}$")

func openLibrary(home string) (*os.Root, error) {
	dir := filepath.Join(home, "stickers")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, record.ErrInvalid
	}
	return os.OpenRoot(dir)
}

func (s *Service) initialize(ctx context.Context) error {
	dir, err := s.files.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	// A concurrent opener must not clean up another opener's pending or
	// just-renamed file before its row commits. Closing dir releases the lock.
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	hashes, err := s.store.StickerHashes(ctx)
	if err != nil {
		return err
	}
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		if _, known := hashes[name]; !e.IsDir() && !known && (fileName.MatchString(name) || strings.HasPrefix(name, ".pending-")) {
			if err := s.files.Remove(name); err != nil {
				return err
			}
		}
	}
	s.registerDefaults(ctx, hashes)
	return ctx.Err()
}

func (s *Service) write(p picture) error {
	tmp := ".pending-" + record.NewID()
	f, err := s.files.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer s.files.Remove(tmp)
	if _, err = f.Write(p.bytes); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = s.files.Rename(tmp, p.SHA256); err != nil {
		return err
	}
	d, err := s.files.Open(".")
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func (s *Service) read(hash string) ([]byte, error) {
	if !fileName.MatchString(hash) {
		return nil, record.ErrInvalid
	}
	b, err := s.files.ReadFile(hash)
	if err == nil && fmt.Sprintf("%x", sha256.Sum256(b)) != hash {
		return nil, record.ErrConflict
	}
	return b, err
}
