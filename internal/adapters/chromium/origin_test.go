package chromium

import recorderr "github.com/dearsprout/sprout/internal/shared/record"

import (
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

import (
	"context"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/capabilities/browser"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestChromiumApprovedDocumentOrigin(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM to test against an installed browser")
	}
	const first = "http://first.test"
	const second = "http://second.test"
	var crossed atomic.Int32
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Cache-Control", "no-store")
		if r.Host == "second.test" {
			crossed.Add(1)
			_, _ = io.WriteString(w, "<title>Second</title><p>second site text</p><button>Other</button>")
			return
		}
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, second+"/other", http.StatusFound)
		case "/same-origin":
			http.Redirect(w, r, "/start", http.StatusFound)
		default:
			_, _ = fmt.Fprintf(w, `<title>First</title><p>first site text</p>
				<a href="/redirect">Follow redirect</a>
				<button onclick='location.href=%q'>Script navigation</button>`, second+"/other")
		}
	}))
	defer fixture.Close()
	launcher := New(Config{Executable: executable})
	endpoint := strings.TrimPrefix(fixture.URL, "http://")
	launcher.testHosts = map[string]string{"first.test:80": endpoint, "second.test:80": endpoint}

	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	launchApproved := func(t *testing.T) browsercontract.Engine {
		t.Helper()
		engine, err := launcher.Launch(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(engine.Close)
		if err := engine.SetApprovedOrigin(ctx, first); err != nil {
			t.Fatal(err)
		}
		return engine
	}
	// A blocked GET remains pending in its tab, even on a retry at the
	// original site. Exercise each navigation in a fresh window.
	for _, element := range []string{"Follow redirect", "Script navigation"} {
		t.Run(element, func(t *testing.T) {
			engine := launchApproved(t)
			start, err := engine.Navigate(ctx, first+"/start")
			if err != nil {
				t.Fatal(err)
			}
			page, err := engine.Click(ctx, refNamed(t, start, element))
			assertBlockedPage(t, page, err)
			page, err = engine.Navigate(ctx, first+"/start")
			assertBlockedPage(t, page, err)
			var pending *browsercontract.NavigationApproval
			if !errors.As(err, &pending) || pending.Origin != second {
				t.Fatalf("retry did not preserve the pending destination: %v", err)
			}
		})
	}
	engine := launchApproved(t)
	page, err := engine.Navigate(ctx, first+"/same-origin")
	if err != nil || page.Title != "First" || page.URL != first+"/start" {
		t.Fatalf("same-origin redirect = %+v, %v", page, err)
	}
	page, err = engine.Navigate(ctx, first+"/redirect")
	assertBlockedPage(t, page, err)
	page, err = engine.Navigate(ctx, second+"/other")
	assertBlockedPage(t, page, err)
	if got := crossed.Load(); got != 0 {
		t.Fatalf("unapproved top-level requests reached the second site %d times", got)
	}
	if err := engine.SetApprovedOrigin(ctx, ""); err != nil {
		t.Fatal(err)
	}
	page, err = engine.Navigate(ctx, second+"/other")
	if err != nil || !strings.Contains(page.Text, "second site text") || crossed.Load() == 0 {
		t.Fatalf("manual navigation = %+v, hits = %d, %v", page, crossed.Load(), err)
	}
	oldRef := refNamed(t, page, "Other")
	if err := engine.SetApprovedOrigin(ctx, first); err != nil {
		t.Fatal(err)
	}
	page, err = engine.Inspect(ctx)
	assertBlockedPage(t, page, err)
	if _, err := engine.Click(ctx, oldRef); !errors.Is(err, browsercontract.ErrStale) {
		t.Fatalf("manual reference after applying origin approval = %v", err)
	}
	page, err = engine.Navigate(ctx, first+"/start")
	if err != nil || !strings.Contains(page.Text, "first site text") {
		t.Fatalf("recover approved page = %+v, %v", page, err)
	}
}

func TestChromiumReturnPreservesVerifiedDocument(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM to run")
	}
	var loads atomic.Int32
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		loads.Add(1)
		fmt.Fprint(w, `<title>Verified</title><input id="draft"><p>verified content</p>`)
	}))
	defer fixture.Close()
	launcher := New(Config{Executable: executable})
	endpoint := strings.TrimPrefix(fixture.URL, "http://")
	launcher.testHosts = map[string]string{"first.test:80": endpoint, "second.test:80": endpoint}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	store := &returnTestStore{}
	manager := browser.New(ctx, store, launcher, browser.WithNavigationAuthorizer(store))
	defer func() { cancel(); manager.Wait() }()
	opened, err := manager.OpenApproved(ctx, "session", "", "window", "", "http://first.test/start", "http://first.test")
	if err != nil {
		t.Fatal(err)
	}
	manual, err := manager.Act(ctx, "session", "window", browsercontract.User, browsercontract.Action{Kind: "takeover", Revision: opened.Run.Revision})
	if err != nil {
		t.Fatal(err)
	}
	manual, err = manager.Act(ctx, "session", "window", browsercontract.User, browsercontract.Action{Kind: "navigate", URL: "http://second.test/verified", Revision: manual.Run.Revision})
	if err != nil {
		t.Fatal(err)
	}
	before := loads.Load()
	returned, err := manager.Act(ctx, "session", "window", browsercontract.User, browsercontract.Action{Kind: "return", Revision: manual.Run.Revision})
	if err != nil || returned.Run.Controller != browsercontract.Assistant {
		t.Fatalf("return: %+v %v", returned, err)
	}
	if loads.Load() != before {
		t.Fatal("return reloaded page")
	}
	read, err := manager.Act(ctx, "session", "window", browsercontract.Assistant, browsercontract.Action{Kind: "observe"})
	if err != nil || read.Page == nil || !strings.Contains(read.Page.Text, "verified content") {
		t.Fatalf("read: %+v %v", read, err)
	}
	if loads.Load() != before {
		t.Fatal("authorization reloaded verified page")
	}
}

type returnTestStore struct {
	browsercontract.Store
	mu  sync.Mutex
	run browsercontract.Run
}

func (s *returnTestStore) BrowserRun(_ context.Context, session, id string) (browsercontract.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.run.SessionID != session || s.run.ID != id {
		return browsercontract.Run{}, recorderr.ErrNotFound
	}
	return s.run, nil
}

func (s *returnTestStore) CreateBrowserRun(_ context.Context, run browsercontract.Run) (browsercontract.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run.CreatedAt, run.Revision = time.Now(), 1
	s.run = run
	return run, nil
}

func (s *returnTestStore) UpdateBrowserRun(ctx context.Context, run browsercontract.Run) (browsercontract.Run, error) {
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

func assertBlockedPage(t *testing.T, page browsercontract.Page, err error) {
	t.Helper()
	if !errors.Is(err, browsercontract.ErrBlocked) || page.URL != "" || page.Text != "" || len(page.Elements) != 0 {
		t.Fatalf("cross-origin result = %+v, %v", page, err)
	}
}

func (s *returnTestStore) BrowserNavigationAllowed(context.Context, string, string, string, string) (bool, error) {
	return true, nil
}
