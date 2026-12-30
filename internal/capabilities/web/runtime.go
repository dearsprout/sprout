package web

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"time"

	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

// RuntimeEngine is bound to one call. Scope separates cache and breaker
// state without putting model or runtime names in search diagnostics.
type RuntimeEngine struct {
	Scope string
	Slots chan struct{} // Shared across calls, scopes and registry refreshes.
	EngineFunc
}

var (
	ErrLogin           = errors.New("search login unavailable")
	ErrQuota           = errors.New("search quota exhausted")
	ErrInvalidResponse = errors.New("invalid search result")
)

// A missing binding must not even read another runtime's cached results.
func (s *Service) WithRuntime(engine RuntimeEngine) *Service {
	if s.Runtime == nil || engine.Scope == "" || engine.Slots == nil || engine.EngineFunc == nil {
		return s
	}
	bound := *s
	bound.Sources = append(slices.Clip(s.Sources), Source{Def: *s.Runtime, Engine: engine})
	return &bound
}

// Keep the slot through both state/cache publication and driver shutdown.
// Either can finish first when the source times out.
type runtimeSlot struct {
	slots chan struct{}
	users atomic.Int32
}

func (slot *runtimeSlot) release() {
	if slot.users.Add(-1) == 0 {
		<-slot.slots
	}
}

// Only a full pool needs a preliminary lookup. After admission run checks
// the cache and atomically reserves quota against the latest source state.
func (s *Service) acquireRuntime(ctx context.Context, slots chan struct{}, stateKey, key string) (slot *runtimeSlot, queued time.Duration, hits []Result, cached bool) {
	if ctx.Err() != nil {
		return nil, 0, nil, false
	}
	select {
	case slots <- struct{}{}:
	default:
		if hits, ok, err := s.Store.Cached(ctx, key, s.now()); err != nil || ok {
			return nil, 0, hits, ok && err == nil
		}
		var paused bool
		err := s.Store.UpdateState(ctx, stateKey, func(v *State) { paused = s.now().Before(v.OpenUntil) })
		if err != nil || paused {
			return nil, 0, nil, false
		}
		start := time.Now()
		select {
		case slots <- struct{}{}:
			queued = time.Since(start)
		case <-ctx.Done():
			return nil, time.Since(start), nil, false
		}
	}
	if ctx.Err() != nil {
		<-slots
		return nil, queued, nil, false
	}
	slot = &runtimeSlot{slots: slots}
	slot.users.Store(1)
	return slot, queued, nil, false
}

type runtimeCounts struct{ model, filtered, actions int }

// ReportRuntimeCounts publishes one consistent sample even if the driver
// finishes after the source timeout. Cache hits have no model sample.
func (q Query) ReportRuntimeCounts(model, filtered, actions int) {
	if q.runtimeCounts != nil {
		q.runtimeCounts.Store(&runtimeCounts{model, filtered, actions})
	}
}

func logRuntimeSearch(ctx context.Context, start time.Time, queued time.Duration, available, cached bool, count int, failure string, counts *runtimeCounts) {
	log := telemetry.Logger(ctx)
	if counts != nil {
		log = log.With("model_results", counts.model, "filtered_results", counts.filtered, "search_actions", counts.actions)
	}
	log.InfoContext(ctx, "runtime search", "available", available, "cached", cached, "results", count, "duration_ms", time.Since(start).Milliseconds(), "queue_ms", queued.Milliseconds(), "error_kind", failure)
}
