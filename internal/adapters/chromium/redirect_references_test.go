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
	"sync"
	"testing"
	"time"
)

func TestApprovedRedirectRetainsCurrentDocumentReferences(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM")
	}
	started, deliver := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	releaseBody := func() { releaseOnce.Do(func() { close(deliver) }) }
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			w.Header().Set("Content-Length", "6")
			fmt.Fprint(w, "lo")
			w.(http.Flusher).Flush()
			close(started)
			<-deliver
			fmt.Fprint(w, "aded")
			return
		}
		w.Header().Set("Content-Type", "text/html")
		if r.Host == "source.test" {
			http.Redirect(w, r, "http://destination.test/", http.StatusFound)
			return
		}
		fmt.Fprint(w, `<title>Search</title><script>if(!location.search)fetch('/slow').then(r=>r.text()).then(x=>document.body.dataset.resourceResult=x).catch(()=>document.body.dataset.resourceResult='failed')</script><form role="search"><input name="q" aria-label="Search"><button>Search</button></form>`)
	}))
	defer func() { releaseBody(); site.Close() }()
	l := New(Config{Executable: executable})
	endpoint := strings.TrimPrefix(site.URL, "http://")
	l.testHosts = map[string]string{"source.test:80": endpoint, "destination.test:80": endpoint}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	b, err := l.Launch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	e := b.(*engine)
	e.SetNavigationPolicy(func(_ context.Context, origin string) (bool, error) { return origin == "http://destination.test", nil })
	if err = e.SetApprovedOrigin(ctx, "http://source.test"); err != nil {
		t.Fatal(err)
	}
	page, err := e.Navigate(ctx, "http://source.test/")
	if err != nil {
		t.Fatal(err)
	}
	ref := page.Elements[0].Ref
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// Manager accepts the already-authorized redirect, then prepares this origin
	// on the first input. It must not erase references returned for this document.
	if err = e.SetApprovedOrigin(ctx, "http://destination.test"); err != nil {
		t.Fatal(err)
	}
	releaseBody()
	for {
		var result string
		if err = e.evaluate(ctx, e.world, `document.body.dataset.resourceResult||""`, &result); err != nil {
			t.Fatal(err)
		}
		if result != "" {
			if result != "loaded" {
				t.Fatalf("redirect adoption interrupted resource: %s", result)
			}
			break
		}
		if err = pause(ctx, 10*time.Millisecond); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = e.Type(ctx, ref, "news"); err != nil {
		t.Fatalf("first input after accepted redirect: %v", err)
	}
	// A true document replacement still invalidates the original reference.
	if _, err = e.Navigate(ctx, "http://destination.test/?next=1"); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Type(ctx, ref, "old"); !errors.Is(err, contract.ErrStale) {
		t.Fatalf("old document accepted: %v", err)
	}
}
