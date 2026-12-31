package files

import (
	"context"
	"encoding/json"
	"errors"
	f "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	"io/fs"
	"maps"
	"slices"
	"strings"
)

func (s *Service) SnapshotText(ctx context.Context, session, p string) (f.Document, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snapshotLocked(ctx, session, p)
}
func (s *Service) snapshotLocked(ctx context.Context, session, p string) (f.Document, error) {
	var d f.Document
	if ctx.Err() != nil {
		return d, ctx.Err()
	}
	if _, err := s.validate(p, true); err != nil {
		return d, err
	}
	data, v, err := s.modelDocumentLocked(p)
	if errors.Is(err, fs.ErrNotExist) {
		return d, nil
	}
	if err != nil {
		return d, err
	}
	if len(data) > 1<<20 {
		return d, f.ErrTooLarge
	}
	if !f.ModelPlainText(p, data) {
		return d, f.ErrUnsupported
	}
	var rec modelReadReceipt
	d.Observed = s.loadModelRecord(modelReadKey(session, p), &rec) == nil && rec.Version == v
	d.Text = string(data)
	d.Original = d.Text
	d.Exists = true
	return d, nil
}
func (s *Service) CommitText(ctx context.Context, q f.ModelFileRequest, docs map[string]*f.Document, result string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, found, err := s.modelFileReceiptLocked(q); found || err != nil {
		return err
	}
	names := slices.Sorted(maps.Keys(docs))
	for i, p := range names {
		for _, other := range names[:i] {
			if strings.EqualFold(p, other) || strings.HasPrefix(strings.ToLower(p), strings.ToLower(other)+"/") {
				return f.ErrConflict
			}
		}
		d := docs[p]
		current, err := s.snapshotLocked(ctx, q.SessionID, p)
		if err != nil {
			return err
		}
		if current.Exists != d.Exists || current.Text != d.Original {
			return f.ErrReadRequired
		}
		if d.Dirty && (!f.ModelPlainText(p, []byte(d.Text)) || len(d.Text) > 1<<20) {
			return f.ErrUnsupported
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	body, _ := json.Marshal(q)
	receipt := modelFileReceipt{Signature: digest(body), Status: "pending", Result: result}
	key := modelOperationKey(q.SessionID, q.OperationID)
	if err := s.saveModelRecord(key, receipt); err != nil {
		return err
	}
	var done []string
	for _, p := range names {
		d := docs[p]
		if !d.Dirty {
			continue
		}
		err := ctx.Err()
		if err == nil {
			if d.Deleted {
				err = s.root.Remove(p)
			} else {
				err = s.writeLocked(p, []byte(d.Text), d.Exists, false, true)
			}
		}
		if err != nil {
			for _, name := range slices.Backward(done) {
				orig := docs[name]
				if orig.Exists {
					err = errors.Join(err, s.writeLocked(name, []byte(orig.Original), !orig.Deleted, false, true))
				} else {
					err = errors.Join(err, s.root.Remove(name))
				}
			}
			return errors.Join(f.ErrOutcomeUnknown, err)
		}
		done = append(done, p)
	}
	for _, p := range names {
		d := docs[p]
		if d.Deleted {
			s.changedLocked(p, "deleted")
			continue
		}
		if d.Dirty {
			s.changedLocked(p, "modified")
		}
		if d.Observed {
			if err := s.saveModelRecord(modelReadKey(q.SessionID, p), modelReadReceipt{Version: digest([]byte(d.Text))}); err != nil {
				return errors.Join(f.ErrOutcomeUnknown, err)
			}
		}
	}
	receipt.Status = "completed"
	if err := s.saveModelRecord(key, receipt); err != nil {
		return errors.Join(f.ErrOutcomeUnknown, err)
	}
	return nil
}
