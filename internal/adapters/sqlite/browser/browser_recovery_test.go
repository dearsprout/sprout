package browser_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/capabilities/browser"
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type browserLauncherFunc func(context.Context) (browsercontract.Engine, error)

func (f browserLauncherFunc) Launch(ctx context.Context) (browsercontract.Engine, error) {
	return f(ctx)
}

type browserEngineWithFault struct {
	sqltest.BrowserFixture
	broken bool
}

func (f *browserEngineWithFault) Inspect(ctx context.Context) (browsercontract.Page, error) {
	if f.broken {
		return browsercontract.Page{}, browsercontract.ErrUnavailable
	}
	return f.BrowserFixture.Inspect(ctx)
}

type browserUpdateFault struct {
	browsercontract.Store
	runID           string
	blocked         atomic.Bool
	loseCommitReply atomic.Bool
}

var errBrowserTestWrite = errors.New("simulated browser write failure")

func (f *browserUpdateFault) UpdateBrowserRun(ctx context.Context, run browsercontract.Run) (browsercontract.Run, error) {
	if run.ID == f.runID && f.blocked.Load() {
		return browsercontract.Run{}, errBrowserTestWrite
	}
	saved, err := f.Store.UpdateBrowserRun(ctx, run)
	if err == nil && run.ID == f.runID && f.loseCommitReply.CompareAndSwap(true, false) {
		return saved, errBrowserTestWrite
	}
	return saved, err
}

func TestBrowserTerminalUpdateRetriesUnlockSideChat(t *testing.T) {
	cases := []struct {
		stage   string
		initial browsercontract.Status
		final   browsercontract.Status
	}{
		{"startup write", browsercontract.Starting, browsercontract.Interrupted},
		{"launch failure", browsercontract.Starting, browsercontract.Failed},
		{"explicit close", browsercontract.Ready, browsercontract.Closed},
		{"engine failure", browsercontract.Ready, browsercontract.Interrupted},
	}
	for _, tc := range cases {
		t.Run(tc.stage, func(t *testing.T) {
			store, ctx := sqltest.Database(t)
			session, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
			sqltest.Require(t, err)
			other, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
			sqltest.Require(t, err)
			runID, otherID := recorderr.NewID(), recorderr.NewID()
			writes := &browserUpdateFault{Store: store, runID: runID}
			healthy := &sqltest.BrowserFixture{}
			target := &browserEngineWithFault{}
			engines := []browsercontract.Engine{healthy, target}
			launcher := browserLauncherFunc(func(context.Context) (browsercontract.Engine, error) {
				engine := engines[0]
				engines = engines[1:]
				if engine == target && tc.stage == "launch failure" {
					return engine, browsercontract.ErrUnavailable
				}
				return engine, nil
			})
			lifetime, cancel := context.WithCancel(ctx)
			manager := browser.New(lifetime, writes, launcher)
			defer func() { cancel(); manager.Wait() }()
			const address = "https://example.com/"
			_, err = manager.OpenApproved(ctx, other.ID, "", otherID, "", address, "https://example.com")
			sqltest.Require(t, err)

			if tc.initial == browsercontract.Starting {
				writes.blocked.Store(true)
				_, err = manager.OpenApproved(ctx, session.ID, "", runID, "", address, "https://example.com")
			} else {
				_, err = manager.OpenApproved(ctx, session.ID, "", runID, "", address, "https://example.com")
				sqltest.Require(t, err)
				writes.blocked.Store(true)
				action := "close"
				if tc.stage == "engine failure" {
					target.broken = true
					action = "observe"
				}
				_, err = manager.Act(ctx, session.ID, runID, browsercontract.Assistant, browsercontract.Action{Kind: action})
			}
			if !errors.Is(err, errBrowserTestWrite) || !target.Closed.Load() {
				t.Fatalf("fault = %v, engine closed = %t", err, target.Closed.Load())
			}
			visible, err := manager.Get(ctx, session.ID, runID)
			sqltest.Require(t, err)
			if visible.Status != tc.final || visible.Controller != browsercontract.None || len(visible.AllowedActions) != 0 {
				t.Fatalf("pending terminal snapshot = %+v", visible)
			}
			before, err := store.BrowserRun(ctx, session.ID, runID)
			sqltest.Require(t, err)
			if before.Status != tc.initial || before.Revision != visible.Revision {
				t.Fatalf("persisted run during outage = %+v", before)
			}
			archived := true
			change := chatdata.SessionChange{Archived: &archived}
			if _, err := store.ChangeSession(ctx, session.ID, change); !errors.Is(err, chatdata.ErrSessionBusy) {
				t.Fatalf("archive before terminal commit: %v", err)
			}

			writes.blocked.Store(false)
			after := awaitBrowserStatus(t, store, session.ID, runID, tc.final)
			if after.Revision != before.Revision+1 || after.Controller != browsercontract.None {
				t.Fatalf("terminal write = %+v, previous revision = %d", after, before.Revision)
			}
			if _, err := manager.Act(ctx, other.ID, otherID, browsercontract.Assistant,
				browsercontract.Action{Kind: "observe"}); err != nil || healthy.Closed.Load() {
				t.Fatalf("a different live browser was affected: %v", err)
			}
			if _, err := store.ChangeSession(ctx, other.ID, change); !errors.Is(err, chatdata.ErrSessionBusy) {
				t.Fatalf("a live window stopped protecting its side chat: %v", err)
			}
			_, err = store.ChangeSession(ctx, session.ID, change)
			sqltest.Require(t, err)
			sqltest.Require(t, store.DeleteSession(ctx, session.ID))
			_, err = manager.Act(ctx, other.ID, otherID, browsercontract.Assistant, browsercontract.Action{Kind: "close"})
			sqltest.Require(t, err)
			sqltest.Require(t, store.DeleteSession(ctx, other.ID))
		})
	}
}

func awaitBrowserStatus(t *testing.T, store *sqlite.Store, session, id string, status browsercontract.Status) browsercontract.Run {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		run, err := store.BrowserRun(ctx, session, id)
		sqltest.Require(t, err)
		if run.Status == status {
			return run
		}
		select {
		case <-ctx.Done():
			t.Fatalf("browser run stayed in %s, want %s", run.Status, status)
		case <-tick.C:
		}
	}
}

func TestBrowserTerminalCommitReplyLost(t *testing.T) {
	store, ctx := sqltest.Database(t)
	session, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	runID := recorderr.NewID()
	writes := &browserUpdateFault{Store: store, runID: runID}
	lifetime, cancel := context.WithCancel(ctx)
	manager := browser.New(lifetime, writes, &sqltest.BrowserFixture{})
	defer func() { cancel(); manager.Wait() }()
	start, err := manager.OpenApproved(ctx, session.ID, "", runID, "", "https://example.com/", "https://example.com")
	sqltest.Require(t, err)
	writes.loseCommitReply.Store(true)
	_, err = manager.Act(ctx, session.ID, runID, browsercontract.Assistant, browsercontract.Action{Kind: "close"})
	if !errors.Is(err, errBrowserTestWrite) {
		t.Fatalf("close with missing commit reply: %v", err)
	}
	done := make(chan struct{})
	go func() {
		manager.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("terminal retry did not recognize the prior commit")
	}
	closed, err := store.BrowserRun(ctx, session.ID, runID)
	sqltest.Require(t, err)
	if closed.Status != browsercontract.Closed || closed.Revision != start.Run.Revision+1 {
		t.Fatalf("terminal transition was overwritten: %+v", closed)
	}
	sqltest.Require(t, store.DeleteSession(ctx, session.ID))
}

type delayedBrowserClose struct {
	sqltest.BrowserFixture
	entered chan struct{}
	proceed chan struct{}
}

func (f *delayedBrowserClose) Close() {
	close(f.entered)
	<-f.proceed
	f.BrowserFixture.Close()
}

func TestBrowserKeepsSideChatBusyUntilCloseReturns(t *testing.T) {
	store, ctx := sqltest.Database(t)
	session, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	engine := &delayedBrowserClose{entered: make(chan struct{}), proceed: make(chan struct{})}
	endClose := sync.OnceFunc(func() { close(engine.proceed) })
	launcher := browserLauncherFunc(func(context.Context) (browsercontract.Engine, error) { return engine, nil })
	lifetime, cancel := context.WithCancel(ctx)
	manager := browser.New(lifetime, store, launcher)
	defer func() { endClose(); cancel(); manager.Wait() }()
	runID := recorderr.NewID()
	_, err = manager.OpenApproved(ctx, session.ID, "", runID, "", "https://example.com/", "https://example.com")
	sqltest.Require(t, err)
	result := make(chan error, 1)
	go func() {
		_, err := manager.Act(ctx, session.ID, runID, browsercontract.Assistant, browsercontract.Action{Kind: "close"})
		result <- err
	}()
	select {
	case <-engine.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("close callback did not begin")
	}
	run, err := store.BrowserRun(ctx, session.ID, runID)
	sqltest.Require(t, err)
	if run.Status != browsercontract.Ready {
		t.Fatalf("terminal write preceded engine close: %+v", run)
	}
	endClose()
	sqltest.Require(t, <-result)
	sqltest.Require(t, store.DeleteSession(ctx, session.ID))
}
