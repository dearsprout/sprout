package preview

import (
	"context"
	"errors"
	"log/slog"
	"time"

	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

const quietPeriod = 750 * time.Millisecond

// Schedule runs after commit. Keep only the newest deadline per app, even
// when a render is already underway. Never wait for a renderer or a consumer.
func (s *Service) Schedule(id string, stateChange bool) {
	if !s.available() {
		return
	}
	due := time.Now()
	if stateChange {
		due = due.Add(quietPeriod)
	}
	s.mu.Lock()
	s.pending[id] = due
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Service) next() (string, time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var id string
	var due time.Time
	for app, at := range s.pending {
		if id == "" || at.Before(due) {
			id, due = app, at
		}
	}
	if id == "" {
		return "", 0
	}
	if delay := time.Until(due); delay > 0 {
		return "", delay
	}
	delete(s.pending, id)
	return id, 0
}

// Run owns a single queue for the lifetime of the daemon. On-demand reads
// and this worker use the same renderer slot and persistent cache.
func (s *Service) Run(ctx context.Context, log *slog.Logger) {
	for ctx.Err() == nil {
		id, delay := s.next()
		if id != "" {
			err := s.refresh(ctx, id)
			if err != nil && ctx.Err() == nil && !errors.Is(err, appsdata.ErrPreviewChanged) && !errors.Is(err, recorderr.ErrNotFound) {
				log.WarnContext(ctx, "app preview refresh failed", "appId", id, telemetry.FailureAt("preview.refresh", err))
			}
			continue
		}
		var timer <-chan time.Time
		if delay > 0 {
			timer = time.After(delay)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-timer:
		}
	}
}

func (s *Service) refresh(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	source, err := s.store.AppPreviewSource(ctx, id)
	if err != nil {
		return err
	}
	var failures []error
	ready := false
	for _, layout := range []string{"desktop", "phone"} {
		for _, theme := range []string{"light", "dark"} {
			if _, err := s.image(ctx, id, appsdata.PreviewVariant{Layout: layout, Theme: theme}, source.Version); err != nil {
				if errors.Is(err, appsdata.ErrPreviewChanged) || errors.Is(err, recorderr.ErrNotFound) || ctx.Err() != nil {
					return err
				}
				failures = append(failures, err)
			} else {
				ready = true
			}
		}
	}
	// Let clients use any successful variant while others await a retry.
	if ready {
		if err := s.store.NotifyAppPreview(ctx, id, source.Version); err != nil {
			return err
		}
	}
	return errors.Join(failures...)
}
