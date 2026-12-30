package chromium

import (
	"context"
	"errors"
	"time"

	b "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

var _ b.LivePointerEngine = (*engine)(nil)

const livePointerIdleTimeout = 5 * time.Second

// All fields belong to the engine action slot. This pointer is independent of
// model-authored visual steps, and pinned to the CDP session that received down.
type livePointerState struct {
	owner, gesture, session string
	frame                   frameInfo
	width, height           int
	x, y                    int
	serial                  uint64
	timer                   *time.Timer
}

func (e *engine) beginLivePointer(ctx context.Context, frame b.LiveFrame, anchor manualAnchor, input b.LiveInput) (b.LiveInputResult, error) {
	if input.OwnerID == "" || input.GestureID == "" {
		return b.LiveInputResult{}, b.ErrInvalid
	}
	if err := e.releaseMouse(ctx); err != nil {
		return b.LiveInputResult{}, err
	}
	p := &e.livePointer
	p.owner, p.gesture, p.session = input.OwnerID, input.GestureID, e.documents.rootSession()
	p.frame, p.width, p.height = anchor.Frame, frame.Width, frame.Height
	p.x, p.y = input.X, input.Y
	e.armLivePointerRelease()
	if err := e.dispatchLivePointer(ctx, "mousePressed", 1); err != nil {
		e.cleanupLivePointer(ctx)
		return b.LiveInputResult{}, errors.Join(b.ErrOutcomeUnknown, err)
	}
	return b.LiveInputResult{}, nil
}

func (e *engine) continueLivePointer(ctx context.Context, frame b.LiveFrame, input b.LiveInput) (b.LiveInputResult, error) {
	p := &e.livePointer
	if p.owner == "" || p.owner != input.OwnerID || p.gesture != input.GestureID {
		return b.LiveInputResult{}, b.ErrStale
	}
	e.live.mu.Lock()
	sameDocument := e.live.frameSession == p.session && e.live.frame == p.frame
	e.live.mu.Unlock()
	if !sameDocument || e.documents.rootSession() != p.session || frame.TabID != p.frame.ID ||
		frame.Width != p.width || frame.Height != p.height {
		e.cleanupLivePointer(ctx)
		return b.LiveInputResult{}, b.ErrStale
	}
	// No hit testing or frame-age check between down and up: pointer capture,
	// scrolling and animation are allowed inside the original document.
	p.x, p.y = input.X, input.Y
	var err error
	if input.Kind == "pointer_up" {
		err = e.releaseLivePointer(ctx)
	} else {
		err = e.dispatchLivePointer(ctx, "mouseMoved", 1)
		e.armLivePointerRelease()
	}
	if err != nil {
		e.cleanupLivePointer(ctx)
		return b.LiveInputResult{}, errors.Join(b.ErrOutcomeUnknown, err)
	}
	return b.LiveInputResult{}, nil
}

func (e *engine) dispatchLivePointer(ctx context.Context, kind string, buttons int) error {
	p := &e.livePointer
	return e.pipe.call(ctx, "Input.dispatchMouseEvent", p.session, map[string]any{
		"type": kind, "x": p.x, "y": p.y, "button": "left", "buttons": buttons, "clickCount": 1,
	}, nil)
}

func (e *engine) releaseLivePointer(ctx context.Context) error {
	p := &e.livePointer
	if p.owner == "" {
		return nil
	}
	p.serial++
	if p.timer != nil {
		p.timer.Stop()
	}
	err := e.dispatchLivePointer(ctx, "mouseReleased", 0)
	p.owner, p.gesture = "", ""
	return err
}

func (e *engine) cleanupLivePointer(ctx context.Context) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	_ = e.releaseLivePointer(cleanup)
}

func (e *engine) ReleaseLivePointer(ctx context.Context, owner string) error {
	release, err := e.enter(ctx)
	if err != nil {
		return err
	}
	defer release()
	if owner != "" && e.livePointer.owner == owner {
		return e.releaseLivePointer(ctx)
	}
	return nil
}

func (e *engine) armLivePointerRelease() {
	p := &e.livePointer
	p.serial++
	serial := p.serial
	if p.timer != nil {
		p.timer.Stop()
	}
	p.timer = time.AfterFunc(livePointerIdleTimeout, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		release, err := e.enter(ctx)
		if err != nil {
			return
		}
		defer release()
		if e.livePointer.serial == serial {
			_ = e.releaseLivePointer(ctx)
		}
	})
}
