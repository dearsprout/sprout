package chromium

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

func (e *engine) Click(ctx context.Context, ref string) (browsercontract.Page, error) {
	release, err := e.enter(ctx)
	if err != nil {
		return browsercontract.Page{}, err
	}
	defer release()
	if err := e.releaseMouse(ctx); err != nil {
		return browsercontract.Page{}, errors.Join(browsercontract.ErrOutcomeUnknown, err)
	}
	blocked := e.documents.blockedCount.Load()
	var target struct {
		Reason  string  `json:"reason"`
		Allowed bool    `json:"allowed"`
		Blocked bool    `json:"blocked"`
		X       float64 `json:"x"`
		Y       float64 `json:"y"`
	}
	if err := e.actionTarget(ctx, ref, "click", &target); err != nil {
		return browsercontract.Page{}, err
	}
	if target.Blocked {
		return browsercontract.Page{}, browsercontract.ErrBlocked
	}
	if !target.Allowed {
		return browsercontract.Page{}, targetError(target.Reason)
	}
	if err := e.guardInput(ctx, blocked); err != nil {
		return browsercontract.Page{}, err
	}
	e.forgetObservation()
	if err := e.dispatchClick(ctx, target.X, target.Y); err != nil {
		return browsercontract.Page{}, errors.Join(browsercontract.ErrOutcomeUnknown, err)
	}
	return e.confirmInput(ctx, blocked)
}

func (e *engine) dispatchClick(ctx context.Context, x, y float64) error {
	return e.dispatchClicks(ctx, x, y, "left", 1)
}

func (e *engine) dispatchClicks(ctx context.Context, x, y float64, button string, count int) error {
	before := e.documents.tabIDs()
	if button == "" {
		button = "left"
	}
	for n := 1; n <= max(1, count); n++ {
		for _, kind := range []string{"mousePressed", "mouseReleased"} {
			if err := e.pageCommand(ctx, "Input.dispatchMouseEvent", map[string]any{
				"type": kind, "x": x, "y": y, "button": button, "clickCount": n,
			}, nil); err != nil {
				return err
			}
		}
	}
	return e.waitForInputEffects(ctx, before)
}

// Handlers may schedule a DOM update, popup or navigation after the CDP
// input acknowledgement. Observe once per action, before looking for a new
// tab. A navigation still in flight is handled by readAfterInput.
func (e *engine) waitForInputEffects(ctx context.Context, before map[string]bool) error {
	if err := pause(ctx, 100*time.Millisecond); err != nil {
		return err
	}
	return e.activatePopup(ctx, before)
}

func (e *engine) Type(ctx context.Context, ref, value string) (browsercontract.Page, error) {
	if len(value) > maxInputBytes || !utf8.ValidString(value) || strings.ContainsRune(value, '\x00') {
		return browsercontract.Page{}, browsercontract.ErrInvalid
	}
	release, err := e.enter(ctx)
	if err != nil {
		return browsercontract.Page{}, err
	}
	defer release()
	if err := e.releaseMouse(ctx); err != nil {
		return browsercontract.Page{}, errors.Join(browsercontract.ErrOutcomeUnknown, err)
	}
	blocked := e.documents.blockedCount.Load()
	var target struct {
		Reason  string `json:"reason"`
		Allowed bool   `json:"allowed"`
		Blocked bool   `json:"blocked"`
	}
	if err := e.actionTarget(ctx, ref, "type", &target); err != nil {
		return browsercontract.Page{}, err
	}
	if target.Blocked {
		return browsercontract.Page{}, browsercontract.ErrBlocked
	}
	if !target.Allowed {
		return browsercontract.Page{}, targetError(target.Reason)
	}
	if err := e.guardInput(ctx, blocked); err != nil {
		return browsercontract.Page{}, err
	}
	e.forgetObservation()
	if value == "" {
		for _, kind := range []string{"keyDown", "keyUp"} {
			err := e.pageCommand(ctx, "Input.dispatchKeyEvent", map[string]any{
				"type": kind, "key": "Backspace", "code": "Backspace", "windowsVirtualKeyCode": 8,
			}, nil)
			if err != nil {
				return browsercontract.Page{}, errors.Join(browsercontract.ErrOutcomeUnknown, err)
			}
		}
	} else if err := e.pageCommand(ctx, "Input.insertText", map[string]string{"text": value}, nil); err != nil {
		return browsercontract.Page{}, errors.Join(browsercontract.ErrOutcomeUnknown, err)
	}
	return e.confirmInput(ctx, blocked)
}

func (e *engine) confirmInput(ctx context.Context, blocked uint64) (browsercontract.Page, error) {
	page, err := e.readAfterInput(ctx, blocked, func(ctx context.Context) (browsercontract.Page, error) {
		return e.inspect(ctx, "", blocked)
	})
	if err != nil {
		return browsercontract.Page{}, inputObservationError(ctx, err)
	}
	return page, nil
}

func (e *engine) readAfterInput(ctx context.Context, blocked uint64, read func(context.Context) (browsercontract.Page, error)) (browsercontract.Page, error) {
	// An input ACK does not mean that its navigation has committed. Keep the
	// same observation budget and retry reads only, never the input itself.
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	for {
		pending, revision := e.documents.navigationState()
		if e.documents.blockedCount.Load() != blocked {
			return browsercontract.Page{}, e.documents.navigationError()
		}
		if pending != nil {
			select {
			case <-pending:
				continue
			case <-ctx.Done():
				return browsercontract.Page{}, ctx.Err()
			case <-e.pipe.done:
				return browsercontract.Page{}, e.pipe.err()
			}
		}
		page, err := read(ctx)
		if err != nil {
			return browsercontract.Page{}, err
		}
		// A commit between getFrameTree and Runtime.evaluate would bind the
		// new DOM to the previous loader and leave every reference stale.
		if next, current := e.documents.navigationState(); next == nil && current == revision {
			return page, nil
		}
		e.refs = nil
	}
}

func inputObservationError(ctx context.Context, err error) error {
	var navigation *browsercontract.NavigationApproval
	approval := browsercontract.TargetApproval(ctx)
	// Only a host-bound ordinary read can retain the known navigation refusal.
	// Reviewed/sensitive controls and transport failures remain outcome-unknown.
	if errors.As(err, &navigation) && !errors.Is(err, browsercontract.ErrOutcomeUnknown) && browsercontract.OrdinaryInput(ctx) && approval.Signature != "" && !approval.AllowReviewed {
		return err
	}
	return errors.Join(browsercontract.ErrOutcomeUnknown, err)
}

func (e *engine) actionTarget(ctx context.Context, ref, kind string, target any) error {
	index, ok := e.refs[ref]
	if !ok {
		return browsercontract.ErrStale
	}
	if e.documents.origin != "" {
		frame, err := e.topFrame(ctx)
		if err != nil {
			return err
		}
		if err := e.checkOrigin(frame.URL); err != nil {
			return err
		}
		if frame.Loader != e.loader {
			return browsercontract.ErrStale
		}
	}
	quotedKind, _ := json.Marshal(kind)
	approval := browsercontract.TargetApproval(ctx)
	signature, _ := json.Marshal(approval.Signature)
	script := actionScript + "(" + strconv.Itoa(index) + ", " + string(quotedKind) + "," + strconv.FormatBool(browsercontract.OrdinaryInput(ctx)) + "," + string(signature) + "," + strconv.FormatBool(approval.AllowReviewed) + ")"
	if err := e.evaluate(ctx, e.world, script, target); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return browsercontract.ErrStale
	}
	return nil
}
