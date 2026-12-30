package files

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"

	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
)

func (s *Service) List(ctx context.Context, q workspacefs.Query) (workspacefs.Page, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listLocked(ctx, q)
}

func (s *Service) listLocked(ctx context.Context, q workspacefs.Query) (workspacefs.Page, error) {
	result := workspacefs.Page{Entries: []workspacefs.Entry{}}
	if q.Limit < 0 || q.Limit > 500 || q.Offset < 0 || q.SinceMS < 0 || len(q.Directories) > workspacefs.MaxBatch || len(q.Extensions) > workspacefs.MaxBatch {
		return result, workspacefs.ErrInvalid
	}
	if q.Limit == 0 {
		q.Limit = 100
	}
	roots := q.Directories
	if len(roots) == 0 {
		roots = []string{q.Path}
	}
	entries := map[string]workspacefs.Entry{}
	visited := map[string]bool{}
	count := 0
	var walk func(string, bool) error
	walk = func(p string, descend bool) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if visited[p] {
			return nil
		}
		visited[p] = true
		count++
		if count > workspacefs.MaxEntries {
			return workspacefs.ErrTooLarge
		}
		e, err := s.statLocked(p)
		if err != nil {
			return err
		}
		if p != "." {
			entries[p] = e
		}
		if e.Kind != "directory" || !descend {
			return nil
		}
		f, err := s.openDir(p)
		if err != nil {
			return err
		}
		names, err := f.Readdirnames(workspacefs.MaxEntries + 1)
		f.Close()
		if err != nil && err != io.EOF {
			return err
		}
		if len(names) > workspacefs.MaxEntries {
			return workspacefs.ErrTooLarge
		}
		for _, name := range names {
			if strings.HasPrefix(strings.ToLower(name), ".sprout-") {
				continue
			}
			child := path.Join(p, name)
			if _, err := s.validate(child, false); errors.Is(err, workspacefs.ErrForbidden) {
				continue
			} else if err != nil {
				return err
			}
			if err := walk(child, false); err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				return err
			}
		}
		return nil
	}
	for _, root := range roots {
		root, err := s.validate(root, false)
		if err != nil {
			return result, err
		}
		result.Path = root
		if err = walk(root, true); err != nil {
			return result, err
		}
		delete(entries, root)
	}
	for _, e := range entries {
		if q.Contains != "" && !strings.Contains(strings.ToLower(e.Name), strings.ToLower(q.Contains)) {
			continue
		}
		if q.SinceMS > 0 && e.ModifiedMS < q.SinceMS {
			continue
		}
		ext := strings.TrimPrefix(strings.ToLower(path.Ext(e.Name)), ".")
		if len(q.Extensions) > 0 {
			match := false
			for _, v := range q.Extensions {
				if strings.EqualFold(strings.TrimPrefix(v, "."), ext) {
					match = true
				}
			}
			if !match {
				continue
			}
		}
		result.Entries = append(result.Entries, e)
	}
	slices.SortFunc(result.Entries, func(a, b workspacefs.Entry) int {
		return strings.Compare(a.Path, b.Path)
	})
	result.Total = len(result.Entries)
	start := min(q.Offset, result.Total)
	end := min(start+q.Limit, result.Total)
	result.HasMore = end < result.Total
	result.Entries = result.Entries[start:end]
	return result, nil
}
