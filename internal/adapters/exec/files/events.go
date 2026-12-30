package files

import (
	"context"
	"errors"
	"fmt"
	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	"github.com/google/uuid"
	"io"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

const eventRetention = 1024

const subscriptionTTL = 30 * time.Minute

type subscription struct {
	paths   []string
	start   uint64
	touched time.Time
}

func (s *Service) Subscribe(q workspacefs.SubscribeRequest) (workspacefs.Subscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(q.Add) > workspacefs.MaxBatch || len(q.Remove) > workspacefs.MaxBatch {
		return workspacefs.Subscription{}, workspacefs.ErrInvalid
	}
	remove := make([]string, 0, len(q.Remove))
	for _, p := range q.Remove {
		p, err := workspacefs.Normalize(p)
		if err != nil {
			return workspacefs.Subscription{}, err
		}
		remove = append(remove, p)
	}
	now := time.Now()
	for id, sub := range s.subscriptions {
		if now.Sub(sub.touched) > subscriptionTTL {
			delete(s.subscriptions, id)
		}
	}
	var sub *subscription
	if q.ConnID != "" {
		sub = s.subscriptions[q.ConnID]
		if sub == nil {
			return workspacefs.Subscription{}, fs.ErrNotExist
		}
	} else {
		if len(s.subscriptions) >= 128 {
			return workspacefs.Subscription{}, workspacefs.ErrTooLarge
		}
		q.ConnID = uuid.NewString()
		sub = &subscription{paths: []string{}, start: s.seq}
		s.subscriptions[q.ConnID] = sub
	}
	if q.Reset {
		sub.paths = []string{}
	}
	result := workspacefs.Subscription{ConnID: q.ConnID, Rejected: []workspacefs.Rejected{}, EventCursor: s.cursorLocked()}
	for _, p := range remove {
		sub.paths = slices.DeleteFunc(sub.paths, func(v string) bool { return v == p })
	}
	for _, p := range q.Add {
		normalized, err := s.validate(p, false)
		if err != nil {
			result.Rejected = append(result.Rejected, workspacefs.Rejected{Path: p, Reason: workspacefs.Code(err)})
			continue
		}
		if !slices.Contains(sub.paths, normalized) {
			if len(sub.paths) >= workspacefs.MaxBatch {
				result.Rejected = append(result.Rejected, workspacefs.Rejected{Path: p, Reason: "too_large"})
				continue
			}
			sub.paths = append(sub.paths, normalized)
		}
	}
	slices.Sort(sub.paths)
	sub.touched = now
	result.Paths = slices.Clone(sub.paths)
	result.Subscribed = len(sub.paths) > 0
	return result, nil
}

func (s *Service) cursorLocked() string { return fmt.Sprintf("%s:%d", s.epoch, s.seq) }

func (s *Service) Cursor() string { s.mu.Lock(); defer s.mu.Unlock(); return s.cursorLocked() }

func (s *Service) EventChanges() <-chan struct{} { return s.changed.Watch() }

func (s *Service) emitLocked(p, operation string, refresh bool) {
	s.seq++
	e := workspacefs.Event{ID: s.cursorLocked(), Seq: s.seq, Type: "fs.updated", Path: p, Operation: operation, RefreshRequired: refresh}
	s.events = append(s.events, e)
	s.changed.Notify()
	if len(s.events) > eventRetention {
		s.events = s.events[len(s.events)-eventRetention:]
	}
}

func (s *Service) changedLocked(p, operation string) {
	s.emitLocked(p, operation, false)
	if operation == "deleted" {
		for key := range s.snapshot {
			if key == p || strings.HasPrefix(key, p+"/") {
				delete(s.snapshot, key)
			}
		}
	} else if e, err := s.statLocked(p); err == nil {
		s.snapshot[p] = fingerprint(e)
	}
}

// Events returns a bounded replay, or an explicit resync event after restart,
// cursor expiry, or a cursor from another instance. There is no silent gap.
func (s *Service) Events(connID, after string) ([]workspacefs.Event, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub := s.subscriptions[connID]
	if sub == nil || time.Since(sub.touched) > subscriptionTTL {
		return nil, "", fs.ErrNotExist
	}
	sub.touched = time.Now()
	current := s.cursorLocked()
	var n uint64
	if after != "" {
		epoch, seq, ok := strings.Cut(after, ":")
		var err error
		n, err = strconv.ParseUint(seq, 10, 64)
		if !ok || err != nil {
			return nil, "", workspacefs.ErrInvalid
		}
		if epoch != s.epoch {
			return []workspacefs.Event{{ID: current, Seq: s.seq, Type: "fs.updated", RefreshRequired: true}}, current, nil
		}
	} else {
		n = sub.start
	}
	if n > s.seq || (len(s.events) > 0 && n < s.events[0].Seq-1) {
		return []workspacefs.Event{{ID: current, Seq: s.seq, Type: "fs.updated", RefreshRequired: true}}, current, nil
	}
	out := []workspacefs.Event{}
	for _, e := range s.events {
		if e.Seq <= n {
			continue
		}
		for _, p := range sub.paths {
			if e.RefreshRequired || p == "." || e.Path == p || strings.HasPrefix(e.Path, p+"/") || strings.HasPrefix(p, e.Path+"/") {
				out = append(out, e)
				break
			}
		}
	}
	return out, current, nil
}

func (s *Service) Watch(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.mu.Lock()
			err := s.scanLocked(ctx, true)
			if err != nil && ctx.Err() == nil {
				s.emitLocked("", "rescan_failed", true)
			}
			s.mu.Unlock()
		}
	}
}

func (s *Service) scanLocked(ctx context.Context, publish bool) error {
	next := map[string]string{}
	count := 0
	var walk func(string, int) error
	walk = func(p string, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if depth > 64 {
			return workspacefs.ErrTooLarge
		}
		count++
		if count > workspacefs.MaxEntries {
			return workspacefs.ErrTooLarge
		}
		info, err := s.root.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return nil
		}
		if strings.EqualFold(p, "browser") {
			return nil
		}
		if workspacefs.PersonaID(p) != "" {
			e, err := s.statLocked(p)
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			next[p] = fingerprint(e)
			return nil
		}
		next[p] = fingerprint(entry(p, info))
		if !info.IsDir() {
			return nil
		}
		dir, err := s.openDir(p)
		if err != nil {
			return err
		}
		defer dir.Close()
		for {
			names, err := dir.Readdirnames(128)
			if err != nil && err != io.EOF {
				return err
			}
			for _, name := range names {
				if strings.HasPrefix(strings.ToLower(name), ".sprout-") {
					continue
				}
				if e := walk(path.Join(p, name), depth+1); e != nil {
					return e
				}
			}
			if err == io.EOF {
				return nil
			}
		}
	}
	if err := walk(".", 0); err != nil {
		return err
	}

	if publish {
		names := []string{}
		for p, v := range next {
			if s.snapshot[p] != v {
				names = append(names, p)
			}
		}
		slices.Sort(names)
		for _, p := range names {
			s.emitLocked(p, "modified", false)
		}
		names = nil
		for p := range s.snapshot {
			if _, ok := next[p]; !ok {
				names = append(names, p)
			}
		}
		slices.Sort(names)
		for _, p := range names {
			s.emitLocked(p, "deleted", false)
		}
	}
	s.snapshot = next
	return nil
}
