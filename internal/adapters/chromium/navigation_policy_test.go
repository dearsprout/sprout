package chromium

import (
	"context"
	"errors"
	"fmt"
	contract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestChromiumRedirectConsentAndPrivateTargetRecovery(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM")
	}
	var granted, denied atomic.Bool
	var arrivals atomic.Int32
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/favicon.ico" {
			w.WriteHeader(204)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		if r.Host == "source.test" {
			http.Redirect(w, r, "http://cdn.test/challenge?token=private-fixture", 302)
			return
		}
		if r.URL.Path != "/challenge" || r.URL.Query().Get("token") != "private-fixture" {
			t.Errorf("redirect target lost: %s", r.URL)
		}
		arrivals.Add(1)
		fmt.Fprint(w, "<title>Verified</title><p>Destination page</p>")
	}))
	defer site.Close()
	l := New(Config{Executable: executable})
	endpoint := strings.TrimPrefix(site.URL, "http://")
	l.testHosts = map[string]string{"source.test:80": endpoint, "cdn.test:80": endpoint}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	browser, err := l.Launch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	e := browser.(*engine)
	e.SetNavigationPolicy(func(_ context.Context, origin string) (bool, error) {
		if origin != "http://cdn.test" {
			return false, nil
		}
		if denied.Load() {
			return false, contract.ErrBlocked
		}
		return granted.Load(), nil
	})
	if err = e.SetApprovedOrigin(ctx, "http://source.test"); err != nil {
		t.Fatal(err)
	}
	_, err = e.Navigate(ctx, "http://source.test/search")
	var approval *contract.NavigationApproval
	if !errors.As(err, &approval) || approval.Origin != "http://cdn.test" || arrivals.Load() != 0 {
		t.Fatalf("unknown redirect: %v hits=%d", err, arrivals.Load())
	}
	for range 2 {
		_, err = e.Inspect(ctx)
		if !errors.As(err, &approval) {
			t.Fatalf("lost actionable redirect: %v", err)
		}
	}
	// Approval changes only the origin. Its exact GET path remains inside Chrome adapter.
	granted.Store(true)
	if err = e.SetApprovedOrigin(ctx, approval.Origin); err != nil {
		t.Fatal(err)
	}
	page, err := e.Navigate(ctx, approval.Origin)
	if err != nil || !strings.Contains(page.Text, "Destination page") || arrivals.Load() != 1 {
		t.Fatalf("resume: page=%+v err=%v hits=%d", page, err, arrivals.Load())
	}
	// A subsequent source->CDN transition uses the saved permission without another prompt.
	if err = e.SetApprovedOrigin(ctx, "http://source.test"); err != nil {
		t.Fatal(err)
	}
	page, err = e.Navigate(ctx, "http://source.test/search")
	if err != nil || !strings.Contains(page.Text, "Destination page") || arrivals.Load() != 2 {
		t.Fatalf("saved grant: page=%+v err=%v hits=%d", page, err, arrivals.Load())
	}
	denied.Store(true)
	_, err = e.Navigate(ctx, "http://source.test/search")
	if !errors.Is(err, contract.ErrBlocked) || errors.As(err, &approval) || arrivals.Load() != 2 {
		t.Fatalf("revoked/denied redirect: %v hits=%d", err, arrivals.Load())
	}
}
