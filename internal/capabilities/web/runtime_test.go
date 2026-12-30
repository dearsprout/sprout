package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

func runtimeService(store Store, slots chan struct{}, search EngineFunc) *Service {
	d := SourceDef{ID: "runtime", Engine: "runtime", Weight: 1, Verticals: []string{"general"}, Timeout: 40 * time.Second}
	return (&Service{Runtime: &d, Store: store}).WithRuntime(RuntimeEngine{Scope: "scope", Slots: slots, EngineFunc: search})
}

func (m *memory) runtimeState() State {
	m.Lock()
	defer m.Unlock()
	return m.states["@runtime/scope"]
}

func TestRuntimeSearchQueueBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var logs bytes.Buffer
		ctx := telemetry.WithLogger(t.Context(), slog.New(slog.NewJSONHandler(&logs, nil)))
		db := &memory{}
		slots := make(chan struct{}, 4)
		// Existing searches have 15 seconds left. The second wave waits 45.
		for range cap(slots) {
			slots <- struct{}{}
		}
		var active atomic.Int32
		s := runtimeService(db, slots, func(ctx context.Context, _ Query) ([]Result, error) {
			if active.Add(1) > 4 {
				t.Error("runtime concurrency exceeded")
			}
			defer active.Add(-1)
			time.Sleep(30 * time.Second)
			return nil, ctx.Err()
		})
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Go(func() {
				res, err := s.Search(ctx, Query{Query: fmt.Sprint("topic ", i)})
				if err != nil || !res.Sources["runtime"].Available {
					t.Error(res, err)
				}
			})
		}
		synctest.Wait()
		time.Sleep(15 * time.Second)
		if state := db.runtimeState(); state.Used != 0 || state.Failures != 0 {
			t.Fatal("charged during queue", state)
		}
		for range cap(slots) {
			<-slots
		}
		wg.Wait()
		synctest.Wait()
		state := db.runtimeState()
		if state.Used != 8 || state.Failures != 0 || !state.OpenUntil.IsZero() || len(slots) != 0 {
			t.Fatal(state, len(slots))
		}
		waits := map[int]int{}
		dec := json.NewDecoder(&logs)
		for range 8 {
			var entry struct {
				Queue    int `json:"queue_ms"`
				Duration int `json:"duration_ms"`
			}
			if err := dec.Decode(&entry); err != nil || entry.Duration-entry.Queue != 30000 {
				t.Fatal(entry, err)
			}
			waits[entry.Queue]++
		}
		if waits[15000] != 4 || waits[45000] != 4 {
			t.Fatal(waits)
		}
	})
}

func TestRuntimeSearchQueuedBehindTimeouts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := &memory{}
		slots := make(chan struct{}, 1)
		var calls atomic.Int32
		s := runtimeService(db, slots, func(ctx context.Context, _ Query) ([]Result, error) {
			calls.Add(1)
			<-ctx.Done()
			time.Sleep(time.Second) // The driver still owns the slot during cleanup.
			return nil, ctx.Err()
		})
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Go(func() {
				if _, err := s.Search(t.Context(), Query{Query: fmt.Sprint("topic ", i)}); !errors.Is(err, ErrSearchUnavailable) {
					t.Error(err)
				}
			})
		}
		for i := 1; i <= 3; i++ {
			time.Sleep(40 * time.Second)
			synctest.Wait()
			state := db.runtimeState()
			if state.Failures != i || state.LastFailure != "timeout" || state.Used != i || int(calls.Load()) != i || len(slots) != 1 {
				t.Fatal(state, calls.Load(), len(slots))
			}
			time.Sleep(time.Second)
		}
		wg.Wait()
		state := db.runtimeState()
		if state.Failures != 3 || state.Used != 3 || state.OpenUntil.Sub(state.LastFailureAt) != time.Minute || calls.Load() != 3 || len(slots) != 0 {
			t.Fatal(state, calls.Load(), len(slots))
		}
	})
}

func TestRuntimeSearchCancelWhileQueued(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := &memory{}
		slots := make(chan struct{}, 1)
		slots <- struct{}{}
		var calls atomic.Int32
		s := runtimeService(db, slots, func(context.Context, Query) ([]Result, error) {
			calls.Add(1)
			return nil, nil
		})
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			_, err := s.Search(ctx, Query{Query: "cancel"})
			done <- err
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		state := db.runtimeState()
		if len(done) != 1 || !errors.Is(<-done, context.Canceled) || state.Failures != 0 || state.Used != 0 || calls.Load() != 0 || len(slots) != 1 {
			t.Fatal(state, calls.Load(), len(slots))
		}
		<-slots
		_, err := s.Search(t.Context(), Query{Query: "next"})
		synctest.Wait()
		if err != nil || calls.Load() != 1 || len(slots) != 0 || db.runtimeState().Used != 1 {
			t.Fatal(err, calls.Load(), len(slots))
		}
	})
}

type runtimeCache struct {
	memory
	hits sync.Map
}

func (m *runtimeCache) Cached(_ context.Context, key string, _ time.Time) ([]Result, bool, error) {
	v, ok := m.hits.Load(key)
	hits, _ := v.([]Result)
	return hits, ok, nil
}

func (m *runtimeCache) Cache(_ context.Context, key string, hits []Result, _ time.Time) error {
	m.hits.Store(key, hits)
	return nil
}

func TestRuntimeSearchRechecksCacheAfterQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := &runtimeCache{}
		slots := make(chan struct{}, 1)
		var calls atomic.Int32
		s := runtimeService(db, slots, func(context.Context, Query) ([]Result, error) {
			calls.Add(1)
			time.Sleep(10 * time.Second)
			return []Result{{URL: "https://example.org/item"}}, nil
		})
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() {
				res, err := s.Search(t.Context(), Query{Query: "same"})
				if err != nil || len(res.Results) != 1 {
					t.Error(res, err)
				}
			})
		}
		wg.Wait()
		if state := db.runtimeState(); state.Used != 1 || calls.Load() != 1 || len(slots) != 0 {
			t.Fatal(state, calls.Load(), len(slots))
		}
	})
}
