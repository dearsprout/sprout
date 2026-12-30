package browser

import recorderr "github.com/dearsprout/sprout/internal/shared/record"

import (
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

import (
	"context"
	"errors"
)

func (m *Manager) ApplyLiveInput(ctx context.Context, viewer *LiveSubscription, frame browsercontract.StreamFrame, id string, input browsercontract.LiveInput) (browsercontract.Snapshot, browsercontract.LiveInputResult, error) {
	if viewer == nil || !viewer.stream.controls(viewer.Frames) {
		return browsercontract.Snapshot{}, browsercontract.LiveInputResult{}, browsercontract.ErrControl
	}
	ctx, cancel := context.WithTimeout(ctx, actionTimeout)
	defer cancel()
	run, slot, err := m.lockWindow(ctx, viewer.Run.SessionID, viewer.Run.ID)
	if err != nil {
		return browsercontract.Snapshot{}, browsercontract.LiveInputResult{}, err
	}
	defer slot.mu.Unlock()
	if slot.stream.Load() != viewer.stream || run.Status != browsercontract.Ready ||
		run.Controller != browsercontract.User || !viewer.stream.controls(viewer.Frames) {
		return browsercontract.Snapshot{}, browsercontract.LiveInputResult{}, browsercontract.ErrControl
	}
	if frame.Revision != run.Revision {
		if input.FocusedInput && input.FocusID != "" {
			return slot.snapshot(run), browsercontract.LiveInputResult{}, browsercontract.ErrStaleFocus
		}
		return slot.snapshot(run), browsercontract.LiveInputResult{}, recorderr.ErrConflict
	}
	if frame.Anchor == "" {
		return slot.snapshot(run), browsercontract.LiveInputResult{}, browsercontract.ErrStale
	}
	if !validRef(id) {
		return slot.snapshot(run), browsercontract.LiveInputResult{}, browsercontract.ErrInvalid
	}
	if _, exists := slot.liveInputs[id]; exists {
		return slot.snapshot(run), browsercontract.LiveInputResult{}, browsercontract.ErrDuplicateInput
	}
	if len(slot.liveInputs) >= 16384 {
		return slot.snapshot(run), browsercontract.LiveInputResult{}, browsercontract.ErrCapacity
	}
	engine, ok := slot.engine.(browsercontract.LiveInputEngine)
	if !ok {
		return slot.snapshot(run), browsercontract.LiveInputResult{}, browsercontract.ErrUnavailable
	}
	slot.previews = nil
	if slot.liveInputs == nil {
		slot.liveInputs = make(map[string]struct{})
	}
	// Keep admission for the window lifetime so a lost receipt on one
	// connection cannot trigger a duplicate dispatch on a later one.
	slot.liveInputs[id] = struct{}{}

	callCtx, finish := context.WithDeadline(ctx, run.ExpiresAt)
	defer finish()
	input.OwnerID = viewer.ownerID
	result, err := engine.ApplyLiveInput(callCtx, frame.LiveFrame, input)
	// Continuous input must not query all targets or persist per-move state.
	if input.GestureID != "" {
		return slot.snapshot(run), result, err
	}
	tabsChanged := slot.refreshTabs(callCtx)
	if err != nil {
		return slot.snapshot(run), browsercontract.LiveInputResult{}, m.handleEngineError(ctx, run, slot, err)
	}
	if result.Page.URL != "" {
		previousURL, previousTitle := run.URL, run.Title
		if run.WorkID == "" {
			run.Title = ""
		}
		setLocation(&run, result.Page)
		if previousURL != run.URL || previousTitle != run.Title || tabsChanged {
			run, err = m.save(ctx, run)
			if err != nil {
				return browsercontract.Snapshot{}, browsercontract.LiveInputResult{}, errors.Join(browsercontract.ErrOutcomeUnknown, err)
			}
		}
	}
	return slot.snapshot(run), result, nil
}

func (m *Manager) InspectLiveFocus(ctx context.Context, viewer *LiveSubscription, frame browsercontract.StreamFrame, focusID string) (browsercontract.LiveFocusView, error) {
	if viewer == nil || !viewer.stream.controls(viewer.Frames) {
		return browsercontract.LiveFocusView{}, browsercontract.ErrControl
	}
	run, slot, err := m.lockWindow(ctx, viewer.Run.SessionID, viewer.Run.ID)
	if err != nil {
		return browsercontract.LiveFocusView{}, err
	}
	defer slot.mu.Unlock()
	if slot.stream.Load() != viewer.stream || run.Status != browsercontract.Ready ||
		run.Controller != browsercontract.User || !viewer.stream.controls(viewer.Frames) {
		return browsercontract.LiveFocusView{}, browsercontract.ErrControl
	}
	if frame.Revision != run.Revision {
		return browsercontract.LiveFocusView{}, browsercontract.ErrStaleFocus
	}
	engine, ok := slot.engine.(browsercontract.LiveFocusEngine)
	if !ok {
		return browsercontract.LiveFocusView{}, browsercontract.ErrUnavailable
	}
	return engine.InspectLiveFocus(ctx, frame.LiveFrame, focusID)
}

// Cleanup is allowed after control revocation, but only for this viewer's owner.
func (m *Manager) ReleaseLivePointer(ctx context.Context, viewer *LiveSubscription) error {
	if viewer == nil {
		return nil
	}
	slot := m.lookup(windowKey{viewer.Run.SessionID, viewer.Run.ID})
	if slot == nil {
		return nil
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if engine, ok := slot.engine.(browsercontract.LivePointerEngine); ok {
		return engine.ReleaseLivePointer(ctx, viewer.ownerID)
	}
	return nil
}
