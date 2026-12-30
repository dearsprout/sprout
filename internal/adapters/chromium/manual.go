package chromium

import (
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

var _ browsercontract.ManualEngine = (*engine)(nil)

const maxScrollDelta = 4096

type manualViewport struct {
	OffsetX      float64 `json:"offsetX"`
	OffsetY      float64 `json:"offsetY"`
	PageX        float64 `json:"pageX"`
	PageY        float64 `json:"pageY"`
	ClientWidth  float64 `json:"clientWidth"`
	ClientHeight float64 `json:"clientHeight"`
	Scale        float64 `json:"scale"`
}

type manualAnchor struct {
	Frame    frameInfo
	Viewport manualViewport
	Epoch    uint64
}

func (a manualAnchor) fingerprint() (string, error) {
	data, err := json.Marshal(a)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:]), nil
}

func (e *engine) manualAnchor(ctx context.Context) (manualAnchor, error) {
	if e.documents.origin != "" {
		return manualAnchor{}, browsercontract.ErrControl
	}
	f, err := e.topFrame(ctx)
	if err != nil {
		return manualAnchor{}, err
	}
	if f.ID == "" || f.Loader == "" || f.URL == "" {
		return manualAnchor{}, browsercontract.ErrStale
	}
	if len(f.URL)+len(f.Fragment) > 4096 {
		return manualAnchor{}, browsercontract.ErrBlocked
	}
	var result struct {
		Viewport manualViewport `json:"cssVisualViewport"`
	}
	if err := e.pageCommand(ctx, "Page.getLayoutMetrics", nil, &result); err != nil {
		return manualAnchor{}, err
	}
	if result.Viewport.Scale != 1 || result.Viewport.ClientWidth <= 0 || result.Viewport.ClientHeight <= 0 {
		return manualAnchor{}, browsercontract.ErrStale
	}
	return manualAnchor{Frame: f, Viewport: result.Viewport, Epoch: e.manualEpoch}, nil
}

// CaptureManualFrame binds a PNG to the document and scroll position sampled
// on both sides of the capture. The caller keeps the anchor server-side.
func (e *engine) CaptureManualFrame(ctx context.Context) (browsercontract.ManualFrame, error) {
	release, err := e.enter(ctx)
	if err != nil {
		return browsercontract.ManualFrame{}, err
	}
	defer release()
	before, err := e.manualAnchor(ctx)
	if err != nil {
		return browsercontract.ManualFrame{}, err
	}
	if err := e.checkDocumentURL(ctx, before.Frame.URL); err != nil {
		return browsercontract.ManualFrame{}, err
	}
	body, _, err := e.capturePNG(ctx)
	if err != nil {
		return browsercontract.ManualFrame{}, err
	}
	after, err := e.manualAnchor(ctx)
	if err != nil {
		return browsercontract.ManualFrame{}, err
	}
	if before != after {
		return browsercontract.ManualFrame{}, browsercontract.ErrStale
	}
	frame := browsercontract.ManualFrame{PNG: body, Width: e.documents.viewport.Width, Height: e.documents.viewport.Height}
	if before.Frame.URL != "about:blank" {
		frame.Anchor, err = before.fingerprint()
	}
	return frame, err
}

func validManualInput(frame browsercontract.ManualFrame, input browsercontract.ManualInput) bool {
	if input.X < 0 || input.X >= frame.Width || input.Y < 0 || input.Y >= frame.Height {
		return false
	}
	switch input.Kind {
	case "pointer_click":
		return input.DeltaX == 0 && input.DeltaY == 0
	case "scroll":
		return (input.DeltaX != 0 || input.DeltaY != 0) &&
			input.DeltaX >= -maxScrollDelta && input.DeltaX <= maxScrollDelta &&
			input.DeltaY >= -maxScrollDelta && input.DeltaY <= maxScrollDelta
	default:
		return false
	}
}

func (e *engine) ApplyManualInput(ctx context.Context, frame browsercontract.ManualFrame, input browsercontract.ManualInput) (browsercontract.Page, error) {
	if !validManualInput(frame, input) {
		return browsercontract.Page{}, browsercontract.ErrInvalid
	}
	release, err := e.enter(ctx)
	if err != nil {
		return browsercontract.Page{}, err
	}
	defer release()
	if frame.Width != e.documents.viewport.Width || frame.Height != e.documents.viewport.Height {
		return browsercontract.Page{}, browsercontract.ErrStale
	}
	anchor, err := e.manualAnchor(ctx)
	if err != nil {
		return browsercontract.Page{}, err
	}
	fingerprint, err := anchor.fingerprint()
	if err != nil {
		return browsercontract.Page{}, err
	}
	if fingerprint != frame.Anchor {
		return browsercontract.Page{}, browsercontract.ErrStale
	}
	if float64(input.X) >= anchor.Viewport.ClientWidth || float64(input.Y) >= anchor.Viewport.ClientHeight {
		return browsercontract.Page{}, browsercontract.ErrInvalid
	}
	if err := e.network.validateURL(ctx, anchor.Frame.URL); err != nil {
		return browsercontract.Page{}, err
	}
	if input.Kind == "pointer_click" {
		if err := e.checkManualClick(ctx, anchor.Frame.ID, input); err != nil {
			return browsercontract.Page{}, err
		}
	}
	current, err := e.manualAnchor(ctx)
	if err != nil {
		return browsercontract.Page{}, err
	}
	if current != anchor {
		return browsercontract.Page{}, browsercontract.ErrStale
	}
	if err := ctx.Err(); err != nil {
		return browsercontract.Page{}, err
	}

	e.forgetObservation()
	blocked := e.documents.blockedCount.Load()
	if err := e.dispatchManualInput(ctx, input); err != nil {
		return browsercontract.Page{}, errors.Join(browsercontract.ErrOutcomeUnknown, err)
	}
	return e.confirmInput(ctx, blocked)
}

func (e *engine) checkManualClick(ctx context.Context, frame string, input browsercontract.ManualInput) error {
	var world struct {
		ID int `json:"executionContextId"`
	}
	if err := e.pageCommand(ctx, "Page.createIsolatedWorld", map[string]any{
		"frameId": frame, "worldName": "sprout-manual-input",
	}, &world); err != nil {
		return err
	}
	var hit struct {
		Allowed bool   `json:"allowed"`
		URL     string `json:"url"`
	}
	expression := fmt.Sprintf("%s(%d, %d)", manualClickScript, input.X, input.Y)
	if err := e.evaluate(ctx, world.ID, expression, &hit); err != nil {
		if errors.Is(err, errContextChanged) {
			return browsercontract.ErrStale
		}
		return err
	}
	if !hit.Allowed {
		return browsercontract.ErrBlocked
	}
	if hit.URL != "" {
		return e.network.validateURL(ctx, hit.URL)
	}
	return nil
}

func (e *engine) dispatchManualInput(ctx context.Context, input browsercontract.ManualInput) error {
	if input.Kind == "scroll" {
		before := e.documents.tabIDs()
		if err := e.pageCommand(ctx, "Input.dispatchMouseEvent", map[string]any{
			"type": "mouseWheel", "x": input.X, "y": input.Y, "deltaX": input.DeltaX, "deltaY": input.DeltaY,
		}, nil); err != nil {
			return err
		}
		return e.waitForInputEffects(ctx, before)
	}
	return e.dispatchClick(ctx, float64(input.X), float64(input.Y))
}

type navigationEntry struct {
	ID  int    `json:"id"`
	URL string `json:"url"`
}

type navigationHistory struct {
	Current int               `json:"currentIndex"`
	Entries []navigationEntry `json:"entries"`
}

func (e *engine) history(ctx context.Context) (navigationHistory, error) {
	var history navigationHistory
	err := e.pageCommand(ctx, "Page.getNavigationHistory", nil, &history)
	if err == nil && (history.Current < 0 || history.Current >= len(history.Entries)) {
		err = browsercontract.ErrHistory
	}
	return history, err
}

func (e *engine) NavigateHistory(ctx context.Context, kind string) (browsercontract.Page, error) {
	if kind != "back" && kind != "forward" && kind != "reload" {
		return browsercontract.Page{}, browsercontract.ErrInvalid
	}
	release, err := e.enter(ctx)
	if err != nil {
		return browsercontract.Page{}, err
	}
	defer release()

	before, err := e.topFrame(ctx)
	if err != nil {
		return browsercontract.Page{}, err
	}
	if err := e.checkDocumentURL(ctx, before.URL); err != nil {
		return browsercontract.Page{}, err
	}

	if kind == "reload" {
		return e.reload(ctx, before)
	}
	step := -1
	if kind == "forward" {
		step = 1
	}
	return e.stepHistory(ctx, before, step)
}

func (e *engine) reload(ctx context.Context, before frameInfo) (browsercontract.Page, error) {
	if before.URL == "about:blank" || before.Loader == "" {
		return browsercontract.Page{}, browsercontract.ErrHistory
	}
	if err := ctx.Err(); err != nil {
		return browsercontract.Page{}, err
	}
	e.forgetObservation()
	if err := e.pageCommand(ctx, "Page.reload", map[string]any{
		"loaderId": before.Loader, "checkForRepost": true,
	}, nil); err != nil {
		return browsercontract.Page{}, errors.Join(browsercontract.ErrOutcomeUnknown, err)
	}
	return e.awaitManualNavigation(ctx, before, nil)
}

func (e *engine) stepHistory(ctx context.Context, before frameInfo, step int) (browsercontract.Page, error) {
	history, err := e.history(ctx)
	if err != nil {
		return browsercontract.Page{}, err
	}
	index := history.Current + step
	if index < 0 || index >= len(history.Entries) {
		return browsercontract.Page{}, browsercontract.ErrHistory
	}
	entry := history.Entries[index]
	if err := e.checkDocumentURL(ctx, entry.URL); err != nil {
		return browsercontract.Page{}, err
	}
	current, err := e.topFrame(ctx)
	if err != nil {
		return browsercontract.Page{}, err
	}
	if current != before || history.Entries[history.Current].URL != before.URL+before.Fragment {
		return browsercontract.Page{}, browsercontract.ErrStale
	}
	if err := ctx.Err(); err != nil {
		return browsercontract.Page{}, err
	}
	e.forgetObservation()
	if err := e.pageCommand(ctx, "Page.navigateToHistoryEntry", map[string]int{"entryId": entry.ID}, nil); err != nil {
		return browsercontract.Page{}, errors.Join(browsercontract.ErrOutcomeUnknown, err)
	}
	return e.awaitManualNavigation(ctx, before, &entry)
}

func (e *engine) awaitManualNavigation(ctx context.Context, before frameInfo, entry *navigationEntry) (browsercontract.Page, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	blocked := e.documents.blockedCount.Load()
	for {
		current, err := e.topFrame(ctx)
		if err != nil {
			return browsercontract.Page{}, errors.Join(browsercontract.ErrOutcomeUnknown, err)
		}
		if current != before {
			return e.confirmInput(ctx, blocked)
		}
		if entry != nil && entry.URL == before.URL+before.Fragment {
			// A same-document history entry can have the same URL and loader.
			history, err := e.history(ctx)
			if err != nil {
				return browsercontract.Page{}, errors.Join(browsercontract.ErrOutcomeUnknown, err)
			}
			if history.Entries[history.Current].ID == entry.ID {
				return e.confirmInput(ctx, blocked)
			}
		}
		if err := pause(ctx, 25*time.Millisecond); err != nil {
			return browsercontract.Page{}, errors.Join(browsercontract.ErrOutcomeUnknown, err)
		}
	}
}
