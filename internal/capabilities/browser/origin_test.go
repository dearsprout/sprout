package browser

import recorderr "github.com/dearsprout/sprout/internal/shared/record"

import (
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type originTestStore struct {
	browsercontract.Store
	mu  sync.Mutex
	run browsercontract.Run
}

func (s *originTestStore) BrowserRun(_ context.Context, _, _ string) (browsercontract.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.run.ID == "" {
		return browsercontract.Run{}, recorderr.ErrNotFound
	}
	return s.run, nil
}

func (s *originTestStore) CreateBrowserRun(_ context.Context, run browsercontract.Run) (browsercontract.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run.Revision = 1
	run.CreatedAt = time.Now()
	s.run = run
	return run, nil
}

func (s *originTestStore) UpdateBrowserRun(ctx context.Context, run browsercontract.Run) (browsercontract.Run, error) {
	if err := ctx.Err(); err != nil {
		return browsercontract.Run{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.run.Revision != run.Revision {
		return browsercontract.Run{}, recorderr.ErrConflict
	}
	run.Revision++
	s.run = run
	return run, nil
}

type originTestEngine struct {
	browsercontract.Engine
	origin       string
	address      string
	observeOther string
	resetCount   int
	navigate     func(context.Context) error
	removeGuard  error
	closed       bool
}

func (e *originTestEngine) Launch(context.Context) (browsercontract.Engine, error) { return e, nil }
func (e *originTestEngine) SetApprovedOrigin(ctx context.Context, origin string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if origin == "" && e.removeGuard != nil {
		return e.removeGuard
	}
	e.origin = origin
	return nil
}
func (e *originTestEngine) CurrentURL(context.Context) (string, error) { return e.address, nil }
func (e *originTestEngine) Navigate(ctx context.Context, raw string) (browsercontract.Page, error) {
	if e.navigate != nil {
		if err := e.navigate(ctx); err != nil {
			return browsercontract.Page{}, err
		}
	}
	e.address = raw
	return browsercontract.Page{URL: raw}, nil
}
func (e *originTestEngine) Inspect(context.Context) (browsercontract.Page, error) {
	if e.observeOther != "" {
		return browsercontract.Page{URL: e.observeOther, Text: "unapproved site content"}, nil
	}
	return browsercontract.Page{URL: e.address}, nil
}
func (e *originTestEngine) ResetReferences() { e.resetCount++ }
func (e *originTestEngine) Close()           { e.closed = true }

func TestReturnTransfersControlWithoutReadingOrReloadingPage(t *testing.T) {
	for _, destination := range []string{"https://first.test/results", "https://second.test/verified", "about:blank"} {
		t.Run(destination, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			store, engine := &originTestStore{}, &originTestEngine{}
			manager := New(ctx, store, engine)
			defer func() { cancel(); manager.Wait() }()
			start, err := manager.OpenApproved(ctx, "session", "", "window", "", "https://first.test/start", "https://first.test")
			if err != nil {
				t.Fatal(err)
			}
			manual, err := manager.Act(ctx, "session", "window", browsercontract.User, browsercontract.Action{Kind: "takeover", Revision: start.Run.Revision})
			if err != nil {
				t.Fatal(err)
			}
			engine.address = destination
			engine.navigate = func(context.Context) error { t.Fatal("handoff reloaded the live page"); return nil }
			cancelled, stop := context.WithCancel(ctx)
			stop()
			if _, err := manager.Act(cancelled, "session", "window", browsercontract.User, browsercontract.Action{Kind: "return", Revision: manual.Run.Revision}); !errors.Is(err, context.Canceled) {
				t.Fatalf("cancelled return: %v", err)
			}
			if _, err := manager.Act(ctx, "session", "window", browsercontract.User, browsercontract.Action{Kind: "return", Revision: manual.Run.Revision - 1}); !errors.Is(err, recorderr.ErrConflict) {
				t.Fatalf("stale return: %v", err)
			}
			if _, err := manager.Act(ctx, "session", "window", browsercontract.Assistant, browsercontract.Action{Kind: "observe"}); !errors.Is(err, browsercontract.ErrControl) {
				t.Fatalf("read during user control: %v", err)
			}
			returned, err := manager.Act(ctx, "session", "window", browsercontract.User, browsercontract.Action{Kind: "return", Revision: manual.Run.Revision})
			if err != nil || returned.Run.Controller != browsercontract.Assistant || returned.Run.Revision != manual.Run.Revision+1 || engine.address != destination || engine.origin != "" || engine.resetCount != 2 {
				t.Fatalf("return: %+v %v engine=%+v", returned, err, engine)
			}
			if _, err := manager.Act(ctx, "session", "window", browsercontract.User, browsercontract.Action{Kind: "return", Revision: returned.Run.Revision}); !errors.Is(err, browsercontract.ErrControl) {
				t.Fatalf("double return: %v", err)
			}
			if destination == "about:blank" {
				return
			}
			action := browsercontract.Action{Kind: "observe"}
			denied, err := manager.Act(ctx, "session", "window", browsercontract.Assistant, action)
			var approval *browsercontract.NavigationApproval
			if !errors.As(err, &approval) || denied.Page != nil || engine.origin != "" {
				t.Fatalf("unauthorized page read: %+v %v", denied, err)
			}
			manager.navigation = navigationTestStore{err: browsercontract.ErrBlocked}
			_, err = manager.Act(ctx, "session", "window", browsercontract.Assistant, action)
			if !errors.Is(err, browsercontract.ErrBlocked) || errors.As(err, &approval) {
				t.Fatalf("saved deny offered approval: %v", err)
			}
			manager.navigation = navigationTestStore{allow: true}
			observed, err := manager.Act(ctx, "session", "window", browsercontract.Assistant, action)
			if err != nil || observed.Page == nil || observed.Page.URL != destination || engine.origin == "" {
				t.Fatalf("authorized read: %+v %v", observed, err)
			}
		})
	}
}
