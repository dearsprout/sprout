package files

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"strings"
	"time"
)

// PruneModelImages never holds the file service lock while enumerating the
// directory or looking up references. Both save paths replace the snapshot
// with a fresh temporary file, including when the digest already exists.
func (s *Service) PruneModelImages(ctx context.Context, now time.Time, refs func(context.Context, func(string, string)) error) (int64, error) {
	cutoff := now.Add(-30 * 24 * time.Hour)
	dir, err := s.images.Open(".")
	if err != nil {
		return 0, err
	}
	defer dir.Close()
	candidates := make(map[string]struct{})
	for {
		names, err := dir.Readdirnames(128)
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, err
		}
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		for _, name := range names {
			sum, ok := strings.CutPrefix(name, "model-image-")
			if !ok || len(sum) != 64 || strings.ToLower(sum) != sum {
				continue
			}
			if _, err := hex.DecodeString(sum); err != nil {
				continue
			}
			if info, err := s.images.Lstat(name); err == nil && info.Mode().IsRegular() && info.ModTime().Before(cutoff) {
				candidates[name] = struct{}{}
			}
		}
	}
	if len(candidates) == 0 {
		return 0, nil
	}
	if err := refs(ctx, func(session, sum string) { delete(candidates, imageKey(session, sum)) }); err != nil {
		return 0, err
	}
	var removed int64
	for name := range candidates {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		s.mu.Lock()
		info, err := s.images.Lstat(name)
		if err == nil && info.Mode().IsRegular() && info.ModTime().Before(cutoff) {
			err = s.images.Remove(name)
			if err == nil {
				removed++
			}
		}
		s.mu.Unlock()
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return removed, err
		}
	}
	return removed, nil
}
