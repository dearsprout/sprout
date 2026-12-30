package browser

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
	"time"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type cardEngine struct {
	completionEngine
	disconnected chan struct{}
	publisher    chan func(browsercontract.LiveFrame)
	screenshot   func(context.Context) ([]byte, error)
}

func (e *cardEngine) Launch(context.Context) (browsercontract.Engine, error) { return e, nil }
func (e *cardEngine) Disconnected() <-chan struct{}                          { return e.disconnected }
func (e *cardEngine) Screenshot(ctx context.Context) ([]byte, error) {
	e.captures.Add(1)
	if e.screenshot == nil {
		return nil, browsercontract.ErrUnavailable
	}
	return e.screenshot(ctx)
}
func (e *cardEngine) StreamFrames(ctx context.Context, publish func(browsercontract.LiveFrame)) error {
	select {
	case e.publisher <- publish:
	case <-ctx.Done():
	}
	<-ctx.Done()
	return ctx.Err()
}

func openCard(t *testing.T) (*Manager, *completionStore, *cardEngine, browsercontract.Snapshot) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	store := &completionStore{}
	engine := &cardEngine{disconnected: make(chan struct{}), publisher: make(chan func(browsercontract.LiveFrame))}
	manager := New(ctx, store, engine, WithSnapshots(store))
	t.Cleanup(func() { cancel(); manager.Wait() })
	result, err := manager.OpenApproved(ctx, "session", "", "run", "", "https://example.com/", "https://example.com")
	if err != nil {
		t.Fatal(err)
	}
	return manager, store, engine, result.Run
}

func TestBrowserCardDeadline(t *testing.T) {
	for _, name := range []string{"stored", "missing"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			manager, store, engine, opened := openCard(t)
			if name == "stored" {
				if err := store.SaveBrowserSnapshot(t.Context(), "session", "run", []byte("last PNG"), nil); err != nil {
					t.Fatal(err)
				}
			}
			release := make(chan struct{})
			engine.screenshot = func(ctx context.Context) ([]byte, error) {
				<-ctx.Done()
				// A busy guard can still be unwinding after cancellation.
				select {
				case <-release:
				case <-time.After(2 * time.Second):
				}
				return nil, ctx.Err()
			}
			started := time.Now()
			preview, err := manager.Preview(t.Context(), "session", "run", "")
			close(release)
			if elapsed := time.Since(started); elapsed > 3*time.Second || engine.captures.Load() != 1 {
				t.Fatalf("passive capture took %v, attempts %d", elapsed, engine.captures.Load())
			}
			if name == "stored" {
				if err != nil || string(preview.PNG) != "last PNG" || preview.FrameID != "" {
					t.Fatalf("fallback = %+v, %v", preview, err)
				}
			} else if !errors.Is(err, browsercontract.ErrPreviewUnavailable) {
				t.Fatalf("no fallback: %v", err)
			}
			if engine.closed.Load() {
				t.Fatal("capture deadline closed the browser")
			}
			slot := manager.lookup(windowKey{"session", "run"})
			slot.mu.Lock()
			engine.screenshot = nil
			slot.mu.Unlock()
			if _, err := manager.Act(t.Context(), "session", "run", browsercontract.User, browsercontract.Action{Kind: "takeover", Revision: opened.Revision}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestBrowserCardBusyAndUnavailableKeepWindow(t *testing.T) {
	manager, store, engine, opened := openCard(t)
	check := func(want error) {
		t.Helper()
		started := time.Now()
		preview, err := manager.Preview(t.Context(), "session", "run", "")
		if time.Since(started) > time.Second || !errors.Is(err, want) || preview.FrameID != "" ||
			want == nil && string(preview.PNG) != "old" {
			t.Fatalf("card = %+v, err = %v, want %v", preview, err, want)
		}
	}
	check(browsercontract.ErrPreviewUnavailable)
	slot := manager.lookup(windowKey{"session", "run"})
	if slot == nil || engine.closed.Load() {
		t.Fatal("passive ErrUnavailable terminated an open window")
	}
	func() {
		slot.mu.Lock()
		defer slot.mu.Unlock()
		check(browsercontract.ErrPreviewUnavailable)
		if err := store.SaveBrowserSnapshot(t.Context(), "session", "run", []byte("old"), nil); err != nil {
			t.Fatal(err)
		}
		check(nil)
		if _, err := manager.Preview(t.Context(), "session", "run", "viewer"); !errors.Is(err, browsercontract.ErrBusy) {
			t.Fatalf("busy interactive request used the card fallback: %v", err)
		}
	}()
	check(nil)
	engine.screenshot = func(context.Context) ([]byte, error) { return nil, browsercontract.ErrBlocked }
	check(browsercontract.ErrBlocked)
	updated, err := manager.Act(t.Context(), "session", "run", browsercontract.User, browsercontract.Action{Kind: "takeover", Revision: opened.Revision})
	if err != nil || updated.Run.Controller != browsercontract.User {
		t.Fatalf("window could not be taken over: %+v %v", updated.Run, err)
	}
}

func TestBrowserCardLiveFramesAndUnexpectedExit(t *testing.T) {
	manager, store, engine, opened := openCard(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	manual, err := manager.Act(ctx, "session", "run", browsercontract.User, browsercontract.Action{Kind: "takeover", Revision: opened.Revision})
	if err != nil {
		t.Fatal(err)
	}
	viewer, err := manager.SubscribeFrames(ctx, "session", "run", browsercontract.StreamObserve, manual.Run.Revision)
	if err != nil {
		t.Fatal(err)
	}
	defer viewer.Close()
	var publish func(browsercontract.LiveFrame)
	select {
	case publish = <-engine.publisher:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	frame := func(c color.Gray) browsercontract.LiveFrame {
		t.Helper()
		var buf bytes.Buffer
		img := image.NewGray(image.Rect(0, 0, 1, 1))
		img.SetGray(0, 0, c)
		if err := jpeg.Encode(&buf, img, nil); err != nil {
			t.Fatal(err)
		}
		return browsercontract.LiveFrame{JPEG: buf.Bytes(), Width: 1, Height: 1, Anchor: "private"}
	}
	publish(frame(color.Gray{Y: 0}))
	awaitCompletion(t, func() bool {
		_, err := store.BrowserSnapshot(ctx, "session", "run")
		return err == nil
	})
	latest := frame(color.Gray{Y: 255})
	for range 50 {
		publish(latest)
	}
	check := func() {
		t.Helper()
		preview, err := manager.Preview(ctx, "session", "run", "")
		if err != nil || preview.FrameID != "" || engine.captures.Load() != 0 {
			t.Fatalf("preview during stream or after exit: err=%v frame=%q captures=%d", err, preview.FrameID, engine.captures.Load())
		}
		img, err := png.Decode(bytes.NewReader(preview.PNG))
		if err != nil || color.GrayModel.Convert(img.At(0, 0)).(color.Gray).Y < 250 {
			t.Fatalf("missing latest live PNG: %v", err)
		}
	}
	check()
	slot := manager.lookup(windowKey{"session", "run"})
	func() {
		slot.mu.Lock()
		defer slot.mu.Unlock()
		other := frame(color.Gray{Y: 0})
		other.LiveOnly = true
		publish(other)
		check()
		store.mu.Lock()
		store.archived = true
		store.mu.Unlock()
		_, err := manager.Preview(ctx, "session", "run", "")
		store.mu.Lock()
		store.archived = false
		store.mu.Unlock()
		if !errors.Is(err, recorderr.ErrNotFound) {
			t.Fatalf("archived session read a live frame: %v", err)
		}
	}()
	if store.saves.Load() != 1 {
		t.Fatalf("saved %d times for one burst", store.saves.Load())
	}
	viewer.Close()
	close(engine.disconnected)
	awaitCompletion(t, func() bool { return manager.lookup(windowKey{"session", "run"}) == nil })
	run, err := store.BrowserRun(ctx, "session", "run")
	if err != nil || !engine.closed.Load() || run.Status != browsercontract.Interrupted || run.Controller != browsercontract.None || run.Reason != "browser_exited" {
		t.Fatalf("lost engine = %+v, err = %v", run, err)
	}
	check()
}
