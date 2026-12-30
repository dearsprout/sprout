package chromium

import (
	"context"
	"errors"
	b "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	"time"
)

type pointerState struct {
	held   bool
	x, y   float64
	serial uint64
	timer  *time.Timer
}

func (e *engine) releaseMouse(ctx context.Context) error {
	if err := e.releaseLivePointer(ctx); err != nil {
		return err
	}
	if !e.pointer.held {
		return nil
	}
	e.pointer.serial++
	if e.pointer.timer != nil {
		e.pointer.timer.Stop()
	}
	err := e.pageCommand(ctx, "Input.dispatchMouseEvent", map[string]any{"type": "mouseReleased", "x": e.pointer.x, "y": e.pointer.y, "button": "left", "buttons": 0, "clickCount": 1}, nil)
	e.pointer.held = false
	return err
}
func (e *engine) armMouseRelease() {
	e.pointer.serial++
	serial := e.pointer.serial
	if e.pointer.timer != nil {
		e.pointer.timer.Stop()
	}
	e.pointer.timer = time.AfterFunc(2*time.Minute, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		release, err := e.enter(ctx)
		if err != nil {
			return
		}
		defer release()
		if e.pointer.serial == serial {
			_ = e.releaseMouse(ctx)
		}
	})
}
func (e *engine) dispatchVisualStep(ctx context.Context, s b.Step, x, y float64) error {
	if s.Kind != "mouse_move" && s.Kind != "mouse_up" {
		if err := e.releaseMouse(ctx); err != nil {
			return err
		}
	}
	dispatch := func(kind, button string, buttons int) error {
		return e.pageCommand(ctx, "Input.dispatchMouseEvent", map[string]any{"type": kind, "x": x, "y": y, "button": button, "buttons": buttons, "clickCount": max(1, s.Count)}, nil)
	}
	switch s.Kind {
	case "fill":
		if s.Mode == "append" {
			var ok bool
			err := e.evaluate(ctx, e.world, `(()=>{const e=document.activeElement;if(e.isContentEditable){getSelection()?.collapseToEnd()}else if(e.setSelectionRange){e.setSelectionRange(e.value.length,e.value.length)}else return false;return true})()`, &ok)
			if err != nil {
				return err
			}
			if !ok {
				return b.ErrNotEditable
			}
		}
		if s.Text == "" && s.Mode != "append" {
			return e.stepKey(ctx, "Backspace", nil)
		}
		return e.pageCommand(ctx, "Input.insertText", map[string]string{"text": s.Text}, nil)
	case "mouse_up":
		return e.releaseMouse(ctx)
	case "mouse_down", "hold":
		if err := dispatch("mousePressed", "left", 1); err != nil {
			return err
		}
		e.pointer.held, e.pointer.x, e.pointer.y = true, x, y
		e.armMouseRelease()
		if s.Kind == "hold" {
			err := pause(ctx, time.Duration(min(s.DurationMS, 120000))*time.Millisecond)
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
			defer cancel()
			return errors.Join(err, e.releaseMouse(cleanup))
		}
		return nil
	case "mouse_move":
		if !e.pointer.held {
			return b.ErrInvalid
		}
		if s.DX != nil && s.DY != nil {
			x += *s.DX
			y += *s.DY
		}
		if x < 0 || y < 0 || x >= float64(e.documents.viewport.Width) || y >= float64(e.documents.viewport.Height) {
			return b.ErrNotVisible
		}
		if err := dispatch("mouseMoved", "left", 1); err != nil {
			return err
		}
		e.pointer.x, e.pointer.y = x, y
		e.armMouseRelease()
		return nil
	case "hover":
		return dispatch("mouseMoved", "none", 0)
	case "scroll":
		return e.scrollStep(ctx, s, x, y)
	case "click":
		before := e.documents.tabIDs()
		button := s.Button
		if button == "" {
			button = "left"
		}
		for n := 1; n <= max(1, s.Count); n++ {
			s.Count = n
			if err := dispatch("mousePressed", button, 1); err != nil {
				return err
			}
			if err := dispatch("mouseReleased", button, 0); err != nil {
				return err
			}
		}
		return e.waitForInputEffects(ctx, before)
	}
	return b.ErrUnsupported
}
func (e *engine) dragStep(ctx context.Context, s b.Step, ground b.Grounder) (page b.Page, err error) {
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		release, e2 := e.enter(cleanup)
		if e2 != nil {
			return
		}
		defer release()
		err = errors.Join(err, e.releaseMouse(cleanup))
	}()
	down := b.Step{Kind: "mouse_down", Look: s.FromLook, Within: s.FromWithin}
	page, err = e.ActTarget(ctx, b.Action{Kind: down.Kind, Look: down.Look, Within: down.Within, Ground: ground, Step: &down})
	if err != nil {
		return
	}
	move := b.Step{Kind: "mouse_move", Look: s.ToLook, Within: s.ToWithin}
	page, err = e.ActTarget(ctx, b.Action{Kind: move.Kind, Look: move.Look, Within: move.Within, Ground: ground, Step: &move})
	if err != nil {
		err = errors.Join(b.ErrOutcomeUnknown, err)
	}
	return
}
