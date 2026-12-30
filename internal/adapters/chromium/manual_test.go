package chromium

import (
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestChromiumManualWindow(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM to test against an installed browser")
	}
	var denied, visits atomic.Int32
	var stallNext atomic.Bool
	releaseReload := make(chan struct{})
	private := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		denied.Add(1)
		_, _ = io.WriteString(w, "private")
	}))
	defer private.Close()
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.Path == "/next" {
			visit := visits.Add(1)
			if stallNext.Load() {
				select {
				case <-r.Context().Done():
					return
				case <-releaseReload:
				}
			}
			_, _ = fmt.Fprintf(w, `<!doctype html><title>Second document</title>
				<body style="margin: 0; height: 2400px">
				<div style="position:absolute; left:20px; top:20px">Visit %d</div>
				<button style="position:absolute; left:20px; top:64px; width:180px; height:32px"
					onclick="this.textContent = 'Clicked real button'">Click here</button>
				</body>`, visit)
			return
		}
		_, _ = fmt.Fprintf(w, `<!doctype html><title>First document</title>
			<a style="position:absolute; left:20px; top:20px; width:160px; height:32px" href="/next">Next</a>
			<input style="position:absolute; left:20px; top:70px; width:180px; height:32px" type="file">
			<input style="position:absolute; left:20px; top:120px; width:180px; height:32px" type="password">
			<a style="position:absolute; left:20px; top:170px; width:160px; height:32px" href="%s">Blocked target</a>`, private.URL)
	}))
	defer site.Close()

	const address = "http://manual.test"
	launcher := New(Config{Executable: executable})
	launcher.testHosts = map[string]string{"manual.test:80": strings.TrimPrefix(site.URL, "http://")}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	b, err := launcher.Launch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	manual := b.(browsercontract.ManualEngine)
	capture := func() browsercontract.ManualFrame {
		t.Helper()
		frame, err := manual.CaptureManualFrame(ctx)
		if err != nil || len(frame.PNG) == 0 || frame.Width != browsercontract.DefaultViewportWidth || frame.Height != browsercontract.DefaultViewportHeight {
			t.Fatalf("capture failed or incomplete: %dx%d, %d bytes, %v", frame.Width, frame.Height, len(frame.PNG), err)
		}
		return frame
	}
	click := func(frame browsercontract.ManualFrame, x, y int) (browsercontract.Page, error) {
		t.Helper()
		return manual.ApplyManualInput(ctx, frame, browsercontract.ManualInput{Kind: "pointer_click", X: x, Y: y})
	}
	history := func(action, title string) browsercontract.Page {
		t.Helper()
		page, err := manual.NavigateHistory(ctx, action)
		if err != nil || page.Title != title {
			t.Fatalf("%s = %+v, %v", action, page, err)
		}
		return page
	}

	blank := capture()
	if blank.Anchor != "" {
		t.Fatal("blank document returned an interaction anchor")
	}
	if _, err := click(blank, 40, 30); !errors.Is(err, browsercontract.ErrStale) {
		t.Fatalf("click on blank document = %v", err)
	}
	for _, action := range []string{"back", "forward", "reload"} {
		if _, err := manual.NavigateHistory(ctx, action); !errors.Is(err, browsercontract.ErrHistory) {
			t.Fatalf("%s on a new window = %v", action, err)
		}
	}
	if _, err := b.Navigate(ctx, address); err != nil {
		t.Fatal(err)
	}
	first := capture()
	if _, err := b.Screenshot(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := click(blank, 40, 30); !errors.Is(err, browsercontract.ErrStale) {
		t.Fatalf("old blank frame = %v", err)
	}
	if _, err := click(first, first.Width, 30); !errors.Is(err, browsercontract.ErrInvalid) {
		t.Fatalf("out-of-bounds coordinate = %v", err)
	}
	for _, y := range []int{80, 130, 180} {
		if _, err := click(first, 42, y); !errors.Is(err, browsercontract.ErrBlocked) {
			t.Fatalf("click on a restricted target at y=%d = %v", y, err)
		}
	}
	if denied.Load() != 0 {
		t.Fatal("restricted fixture received a request")
	}
	page, err := click(first, 42, 31)
	if err != nil || page.Title != "Second document" {
		t.Fatalf("visual link click = %+v, %v", page, err)
	}
	second := capture()
	page, err = click(second, 45, 78)
	if err != nil || !strings.Contains(page.Text, "Clicked real button") {
		t.Fatalf("visual button click = %+v, %v", page, err)
	}
	if _, err := click(second, 45, 78); !errors.Is(err, browsercontract.ErrStale) {
		t.Fatalf("already-used click frame = %v", err)
	}
	before := capture()
	if _, err := manual.ApplyManualInput(ctx, before, browsercontract.ManualInput{Kind: "scroll", X: 250, Y: 200, DeltaY: 900}); err != nil {
		t.Fatal(err)
	}
	if _, err := click(before, 45, 78); !errors.Is(err, browsercontract.ErrStale) {
		t.Fatalf("click from before scroll = %v", err)
	}
	engine := b.(*engine)
	scroll, err := engine.manualAnchor(ctx)
	if err != nil || scroll.Viewport.PageY <= 0 {
		t.Fatalf("page did not scroll: offset=%v, %v", scroll.Viewport.PageY, err)
	}
	// A viewport change outside any Sprout action must also invalidate a frame.
	scrolled := capture()
	var world struct {
		ID int `json:"executionContextId"`
	}
	if err := engine.pageCommand(ctx, "Page.createIsolatedWorld", map[string]any{
		"frameId": scroll.Frame.ID, "worldName": "manual-test",
	}, &world); err != nil {
		t.Fatal(err)
	}
	var offset int
	if err := engine.evaluate(ctx, world.ID, "window.scrollTo(0, 0); window.scrollY", &offset); err != nil || offset != 0 {
		t.Fatalf("could not change the page offset: %d, %v", offset, err)
	}
	if _, err := click(scrolled, 45, 78); !errors.Is(err, browsercontract.ErrStale) {
		t.Fatalf("click after an independent viewport change = %v", err)
	}
	history("back", "First document")
	history("forward", "Second document")
	previous := visits.Load()
	history("reload", "Second document")
	if visits.Load() != previous+1 {
		t.Fatalf("reload did not fetch a fresh response: %d to %d visits", previous, visits.Load())
	}
	stale := capture()
	b.ResetReferences()
	if _, err := click(stale, 45, 78); !errors.Is(err, browsercontract.ErrStale) {
		t.Fatalf("click after resetting control = %v", err)
	}
	if _, err := manual.NavigateHistory(ctx, "forward"); !errors.Is(err, browsercontract.ErrHistory) {
		t.Fatalf("forward at the end = %v", err)
	}
	previous = visits.Load()
	stallNext.Store(true)
	reloadCtx, cancelReload := context.WithTimeout(ctx, 2*time.Second)
	_, err = manual.NavigateHistory(reloadCtx, "reload")
	cancelReload()
	stallNext.Store(false)
	close(releaseReload)
	if !errors.Is(err, browsercontract.ErrOutcomeUnknown) || !errors.Is(err, context.DeadlineExceeded) || visits.Load() != previous+1 {
		t.Fatalf("timed-out reload = %v, visits %d to %d", err, previous, visits.Load())
	}
	if _, err := click(stale, 45, 78); !errors.Is(err, browsercontract.ErrStale) {
		t.Fatalf("old frame after a timed-out navigation = %v", err)
	}
	if err := b.SetApprovedOrigin(ctx, address); err != nil {
		t.Fatal(err)
	}
	if _, err := manual.CaptureManualFrame(ctx); !errors.Is(err, browsercontract.ErrControl) {
		t.Fatalf("manual capture while the assistant owns the window = %v", err)
	}
	page, err = engine.ExecuteStep(ctx, browsercontract.Step{Kind: "back"}, nil)
	if err != nil || page.Title != "First document" || page.URL != address+"/" {
		t.Fatalf("assistant history within the approved origin = %+v, %v", page, err)
	}
}
