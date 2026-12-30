package chromium

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/capabilities/browser"
	b "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

func TestSlowDocument(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM")
	}
	const origin = "http://slow.test"
	for _, name := range []string{"content", "blank", "first-byte", "cancel", "denied"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			call, stop := context.WithCancel(ctx)
			defer stop()
			gate := make(chan struct{})
			release := sync.OnceFunc(func() { close(gate) })
			site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/denied":
					t.Error("request passed the network screen")
				case "/content", "/cancel":
					fmt.Fprint(w, `<!doctype html><title>Slow</title><p>First paragraph</p><a href="/control">Next</a><script src="/wait.js"></script>`)
				case "/control":
					fmt.Fprint(w, `<!doctype html><input aria-label="Query"><script src="/wait.js"></script>`)
				case "/blank":
					fmt.Fprint(w, `<!doctype html><title>Blank</title><body><script src="/wait.js"></script>`)
				case "/wait.js", "/first-byte":
					if name == "cancel" {
						stop()
					}
					select {
					case <-gate:
						w.Header().Set("Content-Type", "application/javascript")
						fmt.Fprint(w, `document.body.append("Finished");`)
					case <-r.Context().Done():
					}
				default:
					w.WriteHeader(http.StatusNoContent)
				}
			}))
			defer site.Close()
			defer release()
			config := Config{Executable: executable}
			if name == "denied" {
				config.RequestScreen = func(context.Context, string, map[string]string) error { return b.ErrBlocked }
			}
			launcher := New(config)
			launcher.testHosts = map[string]string{"slow.test:80": strings.TrimPrefix(site.URL, "http://")}
			store := &returnTestStore{}
			manager := browser.New(ctx, store, launcher)
			defer func() { cancel(); manager.Wait() }()
			address := origin + "/" + name
			start := time.Now()
			opened, err := manager.OpenApproved(call, "session", "work", "window", "", address, origin)
			elapsed := time.Since(start)
			run, readErr := store.BrowserRun(ctx, "session", "window")
			t.Logf("open after %s: status=%s reason=%s err=%v", elapsed, run.Status, run.Reason, err)
			if readErr != nil {
				t.Fatal(readErr)
			}
			failures := map[string]error{"first-byte": context.DeadlineExceeded, "cancel": context.Canceled, "denied": b.ErrBlocked}
			if want := failures[name]; want != nil {
				if !errors.Is(err, want) || run.Status != b.Failed || opened.Page != nil {
					t.Fatalf("unexpected open: %+v, %v", opened, err)
				}
				return
			}
			if err != nil || run.Status != b.Ready || opened.Page == nil || opened.Page.URL != address ||
				!opened.Page.Loading || opened.Notice == "" {
				t.Fatalf("expected a usable window: %+v, %v", opened, err)
			}
			act := func(action b.Action) b.Page {
				t.Helper()
				result, err := manager.Act(ctx, "session", "window", b.Assistant, action)
				if err != nil || result.Page == nil || result.Run.Status != b.Ready {
					t.Fatalf("%s: %+v, %v", action.Kind, result.Run, err)
				}
				return *result.Page
			}
			observe := b.Action{Kind: "observe", Observation: &b.Observation{View: "auto"}}
			if name == "blank" {
				if elapsed < 7*time.Second || opened.Page.Text != "" || len(opened.Page.Elements) != 0 || opened.Page.Screenshot != nil {
					t.Fatalf("blank document returned before the read limit or with contents: %+v", opened.Page)
				}
			} else if elapsed >= 7*time.Second || !strings.Contains(opened.Page.Text, "First paragraph") {
				t.Fatalf("missing early content: %+v", opened.Page)
			} else {
				clicked := act(b.Action{Kind: "click", Ref: refNamed(t, *opened.Page, "Next")})
				if !clicked.Loading || clicked.URL != origin+"/control" || clicked.Text != "" || refNamed(t, clicked, "Query") == "" {
					t.Fatalf("missing control on loading page: %+v", clicked)
				}
				if page := act(observe); !page.Loading || refNamed(t, page, "Query") == "" {
					t.Fatalf("observe during load: %+v", page)
				}
				if page := act(b.Action{Kind: "navigate", URL: address}); !page.Loading || !strings.Contains(page.Text, "First paragraph") {
					t.Fatalf("navigate during load: %+v", page)
				}
			}
			release()
			if page := act(observe); page.Loading || !strings.Contains(page.Text, "Finished") {
				t.Fatalf("observe after load: %+v", page)
			}
		})
	}
}
