package browser

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	b "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

type viewportEngine struct {
	cardEngine
	started chan struct{}
	release chan struct{}
	calls   atomic.Int32
	fail    bool
	size    b.Viewport
}

func (e *viewportEngine) Launch(context.Context) (b.Engine, error) { return e, nil }

func (e *viewportEngine) Inspect(ctx context.Context) (b.Page, error) {
	close(e.started)
	select {
	case <-e.release:
		return b.Page{URL: e.address}, nil
	case <-ctx.Done():
		return b.Page{}, ctx.Err()
	}
}

func (e *viewportEngine) ResizeViewport(_ context.Context, size b.Viewport) error {
	e.calls.Add(1)
	if e.fail {
		return b.ErrUnavailable
	}
	e.size = size
	return nil
}

func TestViewportWaitsForAssistantAndPreservesWindow(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	e := &viewportEngine{started: make(chan struct{}), release: make(chan struct{}), size: b.DefaultViewport()}
	e.publisher = make(chan func(b.LiveFrame), 1)
	m := New(ctx, &completionStore{}, e)
	defer func() { cancel(); m.Wait() }()
	const origin = "https://viewport.test"
	open, err := m.OpenApproved(ctx, "session", "", "run", "", origin+"/", origin)
	if err != nil {
		t.Fatal(err)
	}
	resize := func(size b.Viewport) error {
		_, err := m.LiveStreamSnapshot(ctx, "session", "run", b.StreamObserve, &size)
		return err
	}
	action := make(chan error, 1)
	go func() {
		_, err := m.Act(ctx, "session", "run", b.Assistant, b.Action{Kind: "observe", ApprovedOrigin: origin})
		action <- err
	}()
	select {
	case <-e.started:
	case err := <-action:
		t.Fatalf("observe did not start: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	phone := b.Viewport{Width: 390, Height: 720}
	changed := make(chan error, 1)
	go func() { changed <- resize(phone) }()
	select {
	case err := <-changed:
		t.Fatalf("resize raced the observation: %v", err)
	case <-time.After(40 * time.Millisecond):
	}
	if e.calls.Load() != 0 {
		t.Fatal("resized during action")
	}
	close(e.release)
	if err := <-action; err != nil {
		t.Fatal(err)
	}
	if err := <-changed; err != nil {
		t.Fatal(err)
	}
	if err := resize(phone); err != nil || e.calls.Load() != 1 || e.size != phone {
		t.Fatalf("same-size report: %v, %d calls, %+v", err, e.calls.Load(), e.size)
	}
	viewer, err := m.SubscribeFrames(ctx, "session", "run", b.StreamObserve, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer viewer.Close()
	var publish func(b.LiveFrame)
	select {
	case publish = <-e.publisher:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	e.fail = true
	if err := resize(b.DefaultViewport()); err != nil {
		t.Fatal(err)
	}
	run, err := m.Get(ctx, "session", "run")
	if err != nil || run.Status != b.Ready || run.Controller != b.Assistant || run.Revision != open.Run.Revision+1 || e.closed.Load() || e.size != phone {
		t.Fatalf("resize changed run or lost surface: %+v, %v, %+v", run, err, e.size)
	}
	publish(b.LiveFrame{Width: 960, Height: 640, JPEG: []byte("old"), LiveOnly: true})
	select {
	case publish = <-e.publisher:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	publish(b.LiveFrame{Width: e.size.Width, Height: e.size.Height, JPEG: []byte("frame"), LiveOnly: true})
	select {
	case frame := <-viewer.Frames:
		if frame.Width != phone.Width || frame.Height != phone.Height {
			t.Fatalf("wrong fallback size: %+v", frame)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	e.fail = false
	if err := resize(b.DefaultViewport()); err != nil || e.calls.Load() != 3 || e.size != b.DefaultViewport() {
		t.Fatalf("retry after failure: %v, %d calls, %+v", err, e.calls.Load(), e.size)
	}
}

func TestViewportLimits(t *testing.T) {
	narrow := b.Viewport{Width: 599, Height: 1200}
	wide := b.Viewport{Width: 600, Height: 1200}
	if narrow.Scale() != 2 || wide.Scale() != 1 || b.DefaultViewport().Scale() != 1 {
		t.Fatal("incorrect scale at viewport boundary")
	}
	limit := narrow.PNGByteLimit()
	if limit <= b.StandardSnapshotBytes || b.SnapshotByteLimit(1198, 2400) != limit {
		t.Fatal("missing allowance for the largest 2x surface")
	}
	for _, size := range [][2]int{{1197, 2400}, {1198, 2399}, {1200, 2400}, {1198, 2402}, {1440, 1200}} {
		if b.SnapshotByteLimit(size[0], size[1]) != b.StandardSnapshotBytes {
			t.Fatalf("unexpected allowance for %v", size)
		}
	}
}
