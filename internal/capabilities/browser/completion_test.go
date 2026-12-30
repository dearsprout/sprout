package browser

import recorderr "github.com/dearsprout/sprout/internal/shared/record"

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"sync/atomic"
	"testing"
	"time"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

type completionStore struct {
	originTestStore
	saved    browsercontract.StoredSnapshot
	archived bool
	ended    time.Time
	failSave atomic.Bool
	saves    atomic.Int32
}

func (s *completionStore) BrowserChatCompletion(context.Context, string, string) (time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ended, nil
}

func (s *completionStore) BrowserRun(ctx context.Context, session, id string) (browsercontract.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.archived || s.run.SessionID != session || s.run.ID != id {
		return browsercontract.Run{}, recorderr.ErrNotFound
	}
	return s.run, ctx.Err()
}

func (s *completionStore) SaveBrowserSnapshot(ctx context.Context, session, id string, image []byte, tabs json.RawMessage) error {
	s.saves.Add(1)
	if s.failSave.Load() {
		return errors.New("snapshot storage unavailable")
	}
	if _, err := s.BrowserRun(ctx, session, id); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saved = browsercontract.StoredSnapshot{PNG: bytes.Clone(image), TabsJSON: bytes.Clone(tabs), CapturedAt: time.Now()}
	return nil
}

func (s *completionStore) BrowserSnapshot(ctx context.Context, session, id string) (browsercontract.StoredSnapshot, error) {
	if _, err := s.BrowserRun(ctx, session, id); err != nil {
		return browsercontract.StoredSnapshot{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.saved.PNG) == 0 {
		return browsercontract.StoredSnapshot{}, recorderr.ErrNotFound
	}
	return s.saved, nil
}

type completionEngine struct {
	manualTestEngine
	browsercontract.TabEngine
	image        []byte
	captureFails atomic.Bool
	closed       atomic.Bool
	captures     atomic.Int32
}

func (e *completionEngine) Launch(context.Context) (browsercontract.Engine, error) { return e, nil }
func (e *completionEngine) Screenshot(ctx context.Context) ([]byte, error) {
	e.captures.Add(1)
	if e.captureFails.Load() || e.closed.Load() {
		return nil, browsercontract.ErrPreviewUnavailable
	}
	return bytes.Clone(e.image), ctx.Err()
}
func (e *completionEngine) Tabs(context.Context) ([]browsercontract.Tab, error) {
	return []browsercontract.Tab{{ID: "last-tab", URL: "https://example.com/", Title: "Final tab", Active: true}}, nil
}
func (e *completionEngine) Close() { e.closed.Store(true) }

func newCompletionFixture(t *testing.T, work string) (*Manager, *completionStore, *completionEngine, browsercontract.Result) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 32, 24))); err != nil {
		t.Fatal(err)
	}
	store, engine := &completionStore{}, &completionEngine{image: pngData.Bytes()}
	manager := New(ctx, store, engine, WithSnapshots(store))
	t.Cleanup(func() { cancel(); manager.Wait() })
	opened, err := manager.OpenApproved(ctx, "session", work, "run", "", "https://example.com/", "https://example.com")
	if err != nil {
		t.Fatal(err)
	}
	return manager, store, engine, opened
}

func awaitCompletion(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("browser did not finish within the completion polling interval")
}

func TestBrowserCompletionClosesOwnedWorkAndPersistsPreview(t *testing.T) {
	for _, terminal := range []string{"completed", "failed", "cancelled", "interrupted"} {
		t.Run(terminal, func(t *testing.T) {
			manager, store, engine, _ := newCompletionFixture(t, "work")
			store.mu.Lock()
			store.run.WorkStatus = terminal
			store.mu.Unlock()
			awaitCompletion(t, func() bool {
				run, _ := store.BrowserRun(t.Context(), "session", "run")
				return run.Status == browsercontract.Closed
			})
			manager.Wait()
			run, _ := store.BrowserRun(t.Context(), "session", "run")
			if !engine.closed.Load() || run.Reason != "work_"+terminal || run.Controller != browsercontract.None {
				t.Fatalf("completion did not close its browser: %+v", run)
			}
			saved, err := store.BrowserSnapshot(t.Context(), "session", "run")
			if err != nil || !bytes.Equal(saved.PNG, engine.image) || !bytes.Contains(saved.TabsJSON, []byte("last-tab")) {
				t.Fatalf("final snapshot missing: %+v, %v", saved, err)
			}
			// A new manager has no live slot or engine. Historical previews still
			// resolve through storage; interactive frames remain unavailable.
			restarted := New(t.Context(), store, nil, WithSnapshots(store))
			for _, manager := range []*Manager{manager, restarted} {
				preview, err := manager.Preview(t.Context(), "session", "run", "")
				if err != nil || !bytes.Equal(preview.PNG, engine.image) || preview.FrameID != "" {
					t.Fatalf("terminal preview: %+v, %v", preview, err)
				}
				if _, err := manager.Preview(t.Context(), "session", "run", "viewer"); err == nil {
					t.Fatal("terminal image became an interactive frame")
				}
				if _, err := manager.Preview(t.Context(), "other", "run", ""); !errors.Is(err, recorderr.ErrNotFound) {
					t.Fatalf("cross-session preview: %v", err)
				}
			}
			store.mu.Lock()
			store.archived = true
			store.mu.Unlock()
			if _, err := restarted.Preview(t.Context(), "session", "run", ""); !errors.Is(err, recorderr.ErrNotFound) {
				t.Fatalf("archived preview: %v", err)
			}
		})
	}
}

func TestBrowserCompletionKeepsManualAndActiveWorkOpen(t *testing.T) {
	for _, tc := range []struct{ work, status string }{{"", "completed"}, {"work", "queued"}, {"work", "running"}, {"work", ""}} {
		manager, store, engine, _ := newCompletionFixture(t, tc.work)
		store.mu.Lock()
		store.run.WorkStatus = tc.status
		store.mu.Unlock()
		key := windowKey{"session", "run"}
		manager.finishCompletedWork(t.Context(), key, manager.lookup(key))
		if engine.closed.Load() || engine.captures.Load() != 0 {
			t.Fatalf("unrelated lifecycle closed: %+v", tc)
		}
	}
}

func TestBrowserCompletionManualCloseAndExpiryPreserveSnapshot(t *testing.T) {
	for _, expiry := range []bool{false, true} {
		manager, store, engine, opened := newCompletionFixture(t, "")
		if expiry {
			key := windowKey{"session", "run"}
			manager.expire(key, manager.lookup(key), false)
		} else {
			_, err := manager.Act(t.Context(), "session", "run", browsercontract.User, browsercontract.Action{Kind: "close", Revision: opened.Run.Revision})
			if err != nil {
				t.Fatal(err)
			}
		}
		manager.Wait()
		saved, err := store.BrowserSnapshot(t.Context(), "session", "run")
		if err != nil || !bytes.Equal(saved.PNG, engine.image) || !engine.closed.Load() {
			t.Fatalf("close/expiry snapshot missing: %v", err)
		}
	}
}

func TestBrowserCompletionCaptureFailureRetainsLastPreview(t *testing.T) {
	manager, store, engine, opened := newCompletionFixture(t, "")
	if _, err := manager.Preview(t.Context(), "session", "run", ""); err != nil {
		t.Fatal(err)
	}
	engine.captureFails.Store(true)
	_, err := manager.Act(t.Context(), "session", "run", browsercontract.User, browsercontract.Action{Kind: "close", Revision: opened.Run.Revision})
	if err != nil {
		t.Fatal(err)
	}
	manager.Wait()
	run, _ := store.BrowserRun(t.Context(), "session", "run")
	preview, err := manager.Preview(t.Context(), "session", "run", "")
	if err != nil || !bytes.Equal(preview.PNG, engine.image) || !engine.closed.Load() ||
		run.Reason != "" {
		t.Fatalf("failed capture lost last good frame: reason=%s, error=%v", run.Reason, err)
	}
}

func TestBrowserCompletionRetriesSnapshotAfterEngineCloses(t *testing.T) {
	manager, store, engine, opened := newCompletionFixture(t, "")
	store.failSave.Store(true)
	_, err := manager.Act(t.Context(), "session", "run", browsercontract.User, browsercontract.Action{Kind: "close", Revision: opened.Run.Revision})
	if err != nil || !engine.closed.Load() {
		t.Fatalf("failed save kept engine alive: %v", err)
	}
	run, _ := store.BrowserRun(t.Context(), "session", "run")
	if run.Status != browsercontract.Closed || run.Reason != "" {
		t.Fatalf("failed snapshot save hid termination: %+v", run)
	}
	store.failSave.Store(false)
	awaitCompletion(t, func() bool { return manager.lookup(windowKey{"session", "run"}) == nil })
	manager.Wait()
	run, _ = store.BrowserRun(t.Context(), "session", "run")
	preview, err := manager.Preview(t.Context(), "session", "run", "")
	if err != nil || !bytes.Equal(preview.PNG, engine.image) || run.Reason != "" || engine.captures.Load() != 1 {
		t.Fatalf("snapshot retry did not recover saved frame: reason=%s captures=%d err=%v", run.Reason, engine.captures.Load(), err)
	}
}

type slowCompletionStore struct {
	completionStore
	reading, release chan struct{}
}

func (s *slowCompletionStore) BrowserChatCompletion(ctx context.Context, _, _ string) (time.Time, error) {
	select {
	case s.reading <- struct{}{}:
	default:
	}
	select {
	case <-s.release:
		return time.Now().Add(-11 * time.Minute), nil
	case <-ctx.Done():
		return time.Time{}, ctx.Err()
	}
}

func TestBrowserTakeoverDuringIdleCheck(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	store := &slowCompletionStore{reading: make(chan struct{}, 1), release: make(chan struct{})}
	engine := &completionEngine{}
	manager := New(ctx, store, engine)
	defer func() { cancel(); manager.Wait() }()
	opened, err := manager.OpenApproved(ctx, "session", "work", "run", "", "https://example.com/", "https://example.com")
	if err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	store.run.WorkStatus = "completed"
	store.mu.Unlock()
	key := windowKey{"session", "run"}
	done := make(chan struct{})
	go func() {
		defer close(done)
		manager.finishCompletedWork(ctx, key, manager.lookup(key))
	}()
	select {
	case <-store.reading:
	case <-time.After(3 * time.Second):
		t.Fatal("idle check never started")
	}
	_, err = manager.Act(ctx, key.session, key.id, browsercontract.User, browsercontract.Action{Kind: "takeover", Revision: opened.Run.Revision})
	close(store.release)
	<-done
	if err != nil || engine.closed.Load() {
		t.Fatalf("takeover blocked or stale idle check closed the window: %v", err)
	}
}

func TestForegroundBrowserIdleDeadline(t *testing.T) {
	for _, status := range []string{"completed", "failed"} {
		t.Run(status, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			var elapsed atomic.Int64
			base := time.Now()
			clock := func() time.Time { return base.Add(time.Duration(elapsed.Load())) }
			store := &completionStore{}
			engine := &cardEngine{screenshot: func(context.Context) ([]byte, error) { return []byte("preview"), nil }}
			manager := New(ctx, store, engine, WithClock(clock), WithSnapshots(store))
			defer func() { cancel(); manager.Wait() }()
			const origin = "https://example.com"
			_, err := manager.OpenApproved(ctx, "session", "work", "run", "", origin+"/", origin)
			if err != nil {
				t.Fatal(err)
			}
			key := windowKey{"session", "run"}
			slot := manager.lookup(key)
			check := func(after time.Duration, closed bool) {
				t.Helper()
				elapsed.Add(int64(after))
				manager.finishCompletedWork(ctx, key, slot)
				if engine.closed.Load() != closed {
					t.Fatalf("elapsed %v, closed=%v", clock().Sub(base), engine.closed.Load())
				}
			}
			check(12*time.Minute, false)
			store.mu.Lock()
			store.run.WorkStatus, store.ended = status, clock()
			store.mu.Unlock()
			check(9*time.Minute, false)
			observe, err := manager.Act(ctx, key.session, key.id, browsercontract.Assistant, browsercontract.Action{Kind: "observe", ApprovedOrigin: origin})
			if err != nil {
				t.Fatal(err)
			}
			check(9*time.Minute, false)
			owned, err := manager.Act(ctx, key.session, key.id, browsercontract.User, browsercontract.Action{Kind: "takeover", Revision: observe.Run.Revision})
			if err != nil {
				t.Fatal(err)
			}
			check(11*time.Minute, false)
			_, err = manager.Act(ctx, key.session, key.id, browsercontract.User, browsercontract.Action{Kind: "return", Revision: owned.Run.Revision})
			if err != nil {
				t.Fatal(err)
			}
			check(9*time.Minute, false)
			watch := func() *LiveSubscription {
				viewer, err := manager.SubscribeFrames(ctx, key.session, key.id, browsercontract.StreamObserve, 0)
				if err != nil {
					t.Fatal(err)
				}
				return viewer
			}
			first, second := watch(), watch()
			first.Close()
			check(20*time.Minute, false)
			second.Close()
			check(10*time.Minute-time.Nanosecond, false)
			_, err = manager.Preview(ctx, key.session, key.id, "")
			if err != nil {
				t.Fatal(err)
			}
			check(time.Nanosecond, true)
			run, err := store.BrowserRun(ctx, key.session, key.id)
			if err != nil || run.Reason != "work_"+status || run.Status != browsercontract.Closed || store.saves.Load() == 0 {
				t.Fatal(run, err)
			}
		})
	}
}
