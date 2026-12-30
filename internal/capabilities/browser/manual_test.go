package browser

import recorderr "github.com/dearsprout/sprout/internal/shared/record"

import (
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

import (
	"context"
	"errors"
	"slices"
	"testing"
)

type manualTestEngine struct {
	originTestEngine
	inputs       int
	historyCalls int
}

func (e *manualTestEngine) Launch(context.Context) (browsercontract.Engine, error) {
	e.address = "about:blank"
	return e, nil
}

func (e *manualTestEngine) Screenshot(context.Context) ([]byte, error) {
	return []byte("thumbnail"), nil
}

func (e *manualTestEngine) CaptureManualFrame(context.Context) (browsercontract.ManualFrame, error) {
	frame := browsercontract.ManualFrame{PNG: []byte("manual preview"), Width: 960, Height: 640}
	if e.address != "about:blank" {
		frame.Anchor = e.address
	}
	return frame, nil
}

func (e *manualTestEngine) ApplyManualInput(_ context.Context, frame browsercontract.ManualFrame, input browsercontract.ManualInput) (browsercontract.Page, error) {
	if frame.Anchor != e.address {
		return browsercontract.Page{}, browsercontract.ErrStale
	}
	e.inputs++
	return browsercontract.Page{URL: e.address}, nil
}

func (e *manualTestEngine) NavigateHistory(context.Context, string) (browsercontract.Page, error) {
	e.historyCalls++
	return browsercontract.Page{}, browsercontract.ErrHistory
}

func TestManualWindowFramesAreScopedToViewersAndRevision(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	engine := &manualTestEngine{}
	manager := New(ctx, &originTestStore{}, engine)
	defer func() { cancel(); manager.Wait() }()
	const session, window = "session", "manual"

	opened, created, err := manager.OpenManual(ctx, session, window)
	if err != nil || !created || opened.Run.WorkID != "" || opened.Run.Controller != browsercontract.User ||
		!slices.Contains(opened.Run.AllowedActions, "pointer_click") || slices.Contains(opened.Run.AllowedActions, "return") {
		t.Fatalf("opening an independent blank window: %+v, %v", opened, err)
	}
	replay, created, err := manager.OpenManual(ctx, session, window)
	if err != nil || created || replay.Run.Revision != opened.Run.Revision {
		t.Fatalf("replayed opening changed the run: %+v, %v", replay, err)
	}
	blank, err := manager.Preview(ctx, session, window, "viewer-a")
	if err != nil || blank.FrameID != "" || len(blank.PNG) == 0 {
		t.Fatalf("blank window preview: %+v, %v", blank, err)
	}
	navigated, err := manager.Act(ctx, session, window, browsercontract.User, browsercontract.Action{
		Kind: "navigate", URL: "https://public.example/", Revision: opened.Run.Revision,
	})
	if err != nil {
		t.Fatal(err)
	}
	capture := func(viewer string) browsercontract.Preview {
		t.Helper()
		frame, err := manager.Preview(ctx, session, window, viewer)
		if err != nil || len(frame.PNG) == 0 || (frame.FrameID != "") != (viewer != "") {
			t.Fatalf("preview %q: %+v, %v", viewer, frame, err)
		}
		return frame
	}
	first := capture("viewer-a")
	second := capture("viewer-b")
	latest := capture("viewer-a")
	capture("") // An inline thumbnail must not invalidate either viewer.
	x, y := 120, 255
	input := browsercontract.Action{Kind: "pointer_click", Revision: navigated.Run.Revision, X: &x, Y: &y}
	input.FrameID = first.FrameID
	if _, err := manager.Act(ctx, session, window, browsercontract.User, input); !errors.Is(err, browsercontract.ErrStale) {
		t.Fatalf("superseded frame returned %v", err)
	}
	input.FrameID = second.FrameID
	applied, err := manager.Act(ctx, session, window, browsercontract.User, input)
	if err != nil || engine.inputs != 1 {
		t.Fatalf("other viewer input = %+v, error %v, dispatches %d", applied, err, engine.inputs)
	}
	input.FrameID = latest.FrameID
	if _, err := manager.Act(ctx, session, window, browsercontract.User, input); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("old revision returned %v", err)
	}
	input.Revision = applied.Run.Revision
	if _, err := manager.Act(ctx, session, window, browsercontract.User, input); !errors.Is(err, browsercontract.ErrStale) {
		t.Fatalf("old frame with new revision returned %v", err)
	}
	input.FrameID = capture("viewer-b").FrameID
	returned, err := manager.Act(ctx, session, window, browsercontract.User, browsercontract.Action{Kind: "return", Revision: applied.Run.Revision})
	if err != nil || returned.Run.Controller != browsercontract.Assistant || engine.origin != "" {
		t.Fatalf("handoff did not preserve the manual page: %+v, %v", returned, err)
	}
	if _, err := manager.Preview(ctx, session, window, "viewer-b"); !errors.Is(err, browsercontract.ErrControl) {
		t.Fatalf("interactive preview without control returned %v", err)
	}
	for _, kind := range []string{"back", "forward", "reload"} {
		action := browsercontract.Action{Kind: kind, Revision: returned.Run.Revision}
		if _, err := manager.Act(ctx, session, window, browsercontract.User, action); !errors.Is(err, browsercontract.ErrControl) || engine.historyCalls != 0 {
			t.Fatalf("user %s after return = %v, history dispatches %d", kind, err, engine.historyCalls)
		}
	}
	control, err := manager.Act(ctx, session, window, browsercontract.User, browsercontract.Action{Kind: "takeover", Revision: returned.Run.Revision})
	if err != nil {
		t.Fatal(err)
	}
	input.Revision = control.Run.Revision
	for _, kind := range []string{"back", "forward", "reload"} {
		action := browsercontract.Action{Kind: "step", Step: &browsercontract.Step{Kind: kind}}
		if _, err := manager.Act(ctx, session, window, browsercontract.Assistant, action); !errors.Is(err, browsercontract.ErrControl) {
			t.Fatalf("assistant %s during user control = %v", kind, err)
		}
	}
	if _, err := manager.Act(ctx, session, window, browsercontract.User, input); !errors.Is(err, browsercontract.ErrStale) {
		t.Fatalf("pre-handoff frame returned %v", err)
	}
	if _, err := manager.Act(ctx, session, window, browsercontract.User, browsercontract.Action{Kind: "back", Revision: control.Run.Revision}); !errors.Is(err, browsercontract.ErrHistory) || engine.historyCalls != 1 {
		t.Fatalf("empty browser history returned %v, history dispatches %d", err, engine.historyCalls)
	}
	if _, err := manager.Act(ctx, session, window, browsercontract.User, browsercontract.Action{Kind: "close", Revision: control.Run.Revision}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := manager.OpenManual(ctx, session, window); !errors.Is(err, browsercontract.ErrWindowEnded) {
		t.Fatalf("terminal window reopened on retry: %v", err)
	}
}
