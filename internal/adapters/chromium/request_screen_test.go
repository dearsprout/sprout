package chromium

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRequestScreenDoesNotBlockCDPReaderAndChecksActualCarriers(t *testing.T) {
	g := newDocumentGuard(nil)
	p, peer, _ := testProtocol(t, g.handleFrame)
	g.pipe = p
	started := make(chan struct{})
	release := make(chan struct{})
	g.startScreen(t.Context(), func(ctx context.Context, url string, headers map[string]string) error {
		if url != "https://cdn.example.org/pixel?q=private" || headers["Referer"] != "https://example.org/private" {
			t.Error(url, headers)
		}
		close(started)
		select {
		case <-release:
			return errors.New("outbound request denied")
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	t.Cleanup(g.stopScreen)
	raw, _ := json.Marshal(map[string]any{"requestId": "r1", "frameId": "top", "resourceType": "Image", "request": map[string]any{"url": "https://cdn.example.org/pixel?q=private", "method": "GET", "headers": map[string]string{"Referer": "https://example.org/private"}}})
	done := make(chan error, 1)
	go func() { done <- g.handleFrame(frame{Method: "Fetch.requestPaused", Session: "s1", Params: raw}) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked CDP reader")
	}
	<-started
	// An unrelated CDP command is still dispatched during model inference.
	if _, err := p.send("Test.unrelated", "s1", nil); err != nil {
		t.Fatal(err)
	}
	if cmd := receiveCDPCommand(t, peer); cmd.Method != "Test.unrelated" {
		t.Fatal(cmd)
	}
	close(release)
	if cmd := receiveCDPCommand(t, peer); cmd.Method != "Fetch.failRequest" {
		t.Fatal(cmd)
	}
}
func TestRequestScreenDoesNotTurnResourceOriginsIntoNavigationGrants(t *testing.T) {
	g := newDocumentGuard(nil)
	p, peer, _ := testProtocol(t, g.handleFrame)
	g.pipe = p
	g.pages["page"] = &pageDocument{session: "s1", frame: "top", origin: "https://example.org"}
	g.startScreen(t.Context(), func(context.Context, string, map[string]string) error { return nil })
	defer g.stopScreen()
	raw := json.RawMessage(`{"requestId":"r1","frameId":"top","resourceType":"Stylesheet","request":{"url":"https://cdn.example.org/style.css","method":"GET","headers":{}}}`)
	if err := g.handleFrame(frame{Method: "Fetch.requestPaused", Session: "s1", Params: raw}); err != nil {
		t.Fatal(err)
	}
	if cmd := receiveCDPCommand(t, peer); cmd.Method != "Fetch.continueRequest" {
		t.Fatal(cmd)
	}
	// A cross-origin top-level navigation remains blocked even after outbound review passes.
	raw = json.RawMessage(`{"requestId":"r2","frameId":"top","resourceType":"Document","request":{"url":"https://elsewhere.example.org","method":"GET","headers":{}}}`)
	if err := g.handleFrame(frame{Method: "Fetch.requestPaused", Session: "s1", Params: raw}); err != nil {
		t.Fatal(err)
	}
	if cmd := receiveCDPCommand(t, peer); cmd.Method != "Fetch.failRequest" {
		t.Fatal(cmd)
	}
}
func TestRequestScreenCancellationReleasesWorkers(t *testing.T) {
	g := newDocumentGuard(nil)
	p, _, _ := testProtocol(t, g.handleFrame)
	g.pipe = p
	started := make(chan struct{})
	g.startScreen(t.Context(), func(ctx context.Context, _ string, _ map[string]string) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	raw := json.RawMessage(`{"requestId":"r1","resourceType":"Document","request":{"url":"https://example.org","method":"GET","headers":{}}}`)
	if err := g.handleFrame(frame{Method: "Fetch.requestPaused", Session: "s1", Params: raw}); err != nil {
		t.Fatal(err)
	}
	<-started
	done := make(chan struct{})
	go func() { g.stopScreen(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("leaked request checker")
	}
}

func TestChromiumScreensXHRBeforeNetwork(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM")
	}
	var leaked atomic.Int32
	attempted := make(chan struct{}, 1)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/leak" {
			leaked.Add(1)
			w.WriteHeader(204)
			return
		}
		if r.URL.Path == "/favicon.ico" {
			w.WriteHeader(204)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<title>Fixture</title><p>public article</p><script>fetch('/leak?q=synthetic',{headers:{'X-Test-Private':'synthetic'}}).catch(()=>{});</script>`)
	}))
	defer site.Close()
	l := New(Config{Executable: executable, RequestScreen: func(ctx context.Context, address string, headers map[string]string) error {
		if strings.Contains(address, "/leak?") {
			found := false
			for key, value := range headers {
				if strings.EqualFold(key, "X-Test-Private") && value == "synthetic" {
					found = true
				}
			}
			if !found {
				t.Error("actual XHR headers missing")
			}
			select {
			case attempted <- struct{}{}:
			default:
			}
			return errors.New("outbound request denied")
		}
		return nil
	}})
	l.testHosts = map[string]string{"public.test:80": strings.TrimPrefix(site.URL, "http://")}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	b, err := l.Launch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	e := b.(*engine)
	if err = e.SetApprovedOrigin(ctx, "http://public.test"); err != nil {
		t.Fatal(err)
	}
	_, _ = e.Navigate(ctx, "http://public.test/article")
	select {
	case <-attempted:
	case <-ctx.Done():
		t.Fatal("XHR was not screened")
	}
	if leaked.Load() != 0 {
		t.Fatal("private XHR reached the destination")
	}
}
