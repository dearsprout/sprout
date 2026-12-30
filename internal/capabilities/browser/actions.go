package browser

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (m *Manager) Act(ctx context.Context, session, id string, operator browsercontract.Controller, action browsercontract.Action) (result browsercontract.Result, resultErr error) {
	if action.Kind == "takeover" || action.Kind == "return" {
		started := time.Now()
		defer func() {
			code := ""
			if resultErr != nil {
				code = browsercontract.ErrorCode(resultErr)
			}
			slog.InfoContext(ctx, "browser control handoff", "session_id", session, "window_id", id,
				"action", action.Kind, "requested_revision", action.Revision,
				"duration_ms", time.Since(started).Milliseconds(), "success", resultErr == nil,
				"code", code)
		}()
	}
	if err := ctx.Err(); err != nil {
		return browsercontract.Result{}, err
	}
	if operator == browsercontract.Assistant && action.OrdinaryOnly {
		ctx = browsercontract.WithOrdinaryInput(ctx)
	}
	if operator == browsercontract.Assistant && action.ApprovedTarget != nil {
		target := action.ApprovedTarget
		ctx = browsercontract.WithApprovedTarget(ctx, browsercontract.ApprovedTarget{Signature: target.Signature, AllowReviewed: target.Evidence.Classification == "review"})
		action.Ref, action.Look, action.Within = target.Ref, "", ""
		if action.Step != nil {
			s := *action.Step
			s.Ref, s.Look, s.Within = target.Ref, "", ""
			action.Step = &s
		}
	}
	if !validAction(action, operator) {
		return browsercontract.Result{}, browsercontract.ErrInvalid
	}
	run, slot, err := m.lockWindow(ctx, session, id)
	if err != nil {
		return browsercontract.Result{}, err
	}
	defer slot.mu.Unlock()
	if operator == browsercontract.User && action.Revision != run.Revision {
		return browsercontract.Result{}, recorderr.ErrConflict
	}
	if operator == browsercontract.Assistant && action.ExpectedRevision > 0 && action.ExpectedRevision != run.Revision {
		return browsercontract.Result{}, browsercontract.ErrStale
	}
	if attached := slot.device.Load(); attached != nil {
		return m.deviceAction(ctx, run, slot, attached, operator, action)
	}

	defer func() {
		if resultErr == nil {
			now := m.now()
			slot.lastAction.Store(&now)
		}
	}()
	switch action.Kind {
	case "takeover":
		if run.Controller != browsercontract.Assistant {
			return browsercontract.Result{}, browsercontract.ErrControl
		}
		slot.previews = nil
		run.Status, run.Controller, run.Reason = browsercontract.Ready, browsercontract.User, ""
	case "return":
		if run.Controller != browsercontract.User {
			return browsercontract.Result{}, browsercontract.ErrControl
		}
		slot.previews = nil
		// Transfer ownership only. Reading or navigating the page is a separate
		// assistant action and must pass current authorization after the handoff.
		run.Status, run.Controller, run.Reason = browsercontract.Ready, browsercontract.Assistant, ""
	case "close":
		if operator == browsercontract.Assistant && (run.Controller != browsercontract.Assistant || (run.Status != browsercontract.Ready && run.Status != browsercontract.WaitingForUser)) {
			return browsercontract.Result{}, browsercontract.ErrControl
		}
		updated, err := m.finish(ctx, windowKey{session, id}, slot, browsercontract.Closed, "")
		if err != nil {
			return browsercontract.Result{}, err
		}
		return browsercontract.Result{Run: slot.snapshot(updated)}, nil
	default:
		if run.Controller != operator || run.Status != browsercontract.Ready {
			return browsercontract.Result{}, browsercontract.ErrControl
		}
		if operator == browsercontract.User && (isPointerAction(action) || action.Kind == "click" || action.Kind == "type") {
			if stream := slot.stream.Load(); stream != nil && stream.controls(nil) {
				return browsercontract.Result{}, browsercontract.ErrControl
			}
		}
		if operator == browsercontract.Assistant {
			if err := m.syncAssistantOrigin(ctx, run, slot, &action); err != nil {
				logBrowserActionFailure(ctx, run, action, "document_transition", err)
				return browsercontract.Result{}, m.handleEngineError(ctx, run, slot, err)
			}
		}
		if err := slot.prepareOrigin(ctx, operator, action); err != nil {
			logBrowserActionFailure(ctx, run, action, "prepare_origin", err)
			return browsercontract.Result{}, m.handleEngineError(ctx, run, slot, err)
		}
		return m.pageAction(ctx, run, slot, operator, action)
	}

	updated, err := m.save(ctx, run)
	if err != nil {
		return browsercontract.Result{}, err
	}
	if action.Kind == "return" {
		slot.authorizationPending = true
	}
	if action.Kind == "takeover" {
		// Loosen the guard only after the user owns this window in storage.
		if err := slot.setApprovedOrigin(ctx, ""); err != nil {
			return browsercontract.Result{}, m.handleEngineError(ctx, updated, slot, err)
		}
	}
	if action.Kind == "takeover" || action.Kind == "return" {
		slot.engine.ResetReferences()
		if stream := slot.stream.Load(); stream != nil {
			stream.refresh()
		}
	}
	return browsercontract.Result{Run: slot.snapshot(updated)}, nil
}

// Reassign serializes a new delegation with takeover, eviction and expiry.
// The callback commits the new work and its window binding in one transaction.
func (m *Manager) Reassign(ctx context.Context, session, id, work string, assign func() error) error {
	run, slot, err := m.lockWindow(ctx, session, id)
	if err != nil {
		return err
	}
	defer slot.mu.Unlock()
	if run.Runtime != "cloud" || run.Controller != browsercontract.Assistant || run.WorkStatus == "cancelled" || run.WorkStatus == "interrupted" {
		return browsercontract.ErrControl
	}
	if err := assign(); err != nil {
		return err
	}
	slot.owner.Store(&work)
	if stream := slot.stream.Load(); stream != nil {
		if current, err := m.store.BrowserRun(ctx, session, id); err == nil {
			stream.update(current)
		}
	}
	now := m.now()
	slot.lastAction.Store(&now)
	return nil
}

func (m *Manager) lockWindow(ctx context.Context, session, id string) (browsercontract.Run, *window, error) {
	key := windowKey{session, id}
	slot := m.lookup(key)
	if slot == nil {
		_, err := m.store.BrowserRun(ctx, session, id)
		if err != nil {
			return browsercontract.Run{}, nil, err
		}
		return browsercontract.Run{}, nil, browsercontract.ErrUnavailable
	}
	// A resize between two steps must not surface as a busy action.
	for !slot.mu.TryLock() {
		stream := slot.stream.Load()
		if stream == nil {
			return browsercontract.Run{}, nil, browsercontract.ErrBusy
		}
		done := stream.resizing.Load()
		if done == nil {
			// A resize may have finished since TryLock.
			if slot.mu.TryLock() {
				break
			}
			return browsercontract.Run{}, nil, browsercontract.ErrBusy
		}
		select {
		case <-*done:
		case <-ctx.Done():
			return browsercontract.Run{}, nil, ctx.Err()
		}
	}
	run, err := m.store.BrowserRun(ctx, session, id)
	if err == nil && (slot.terminal.Load() != nil || !time.Now().Before(run.ExpiresAt) ||
		(slot.engine == nil && slot.device.Load() == nil) || (run.Status != browsercontract.Ready && run.Status != browsercontract.WaitingForUser)) {
		err = browsercontract.ErrUnavailable
	}
	if err != nil {
		slot.mu.Unlock()
		return browsercontract.Run{}, nil, err
	}
	return run, slot, nil
}

func (m *Manager) pageAction(ctx context.Context, run browsercontract.Run, slot *window, operator browsercontract.Controller, action browsercontract.Action) (browsercontract.Result, error) {
	timeout := actionTimeout
	if action.Step != nil && action.Step.TimeoutMS > 0 {
		timeout = time.Duration(action.Step.TimeoutMS)*time.Millisecond + time.Second
	}
	if action.Step != nil && (action.Step.Look != "" || action.Step.Kind == "drag" || action.Step.Kind == "hold") {
		timeout = 60 * time.Second
	}
	if action.Look != "" {
		timeout = 60 * time.Second
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	slot.busy.Store(true)
	defer slot.busy.Store(false)

	var page browsercontract.Page
	var err error
	if !isPointerAction(action) {
		slot.previews = nil
	}
	switch action.Kind {
	case "step":
		engine, ok := slot.engine.(browsercontract.StepEngine)
		if !ok {
			return browsercontract.Result{}, browsercontract.ErrUnsupported
		}
		page, err = engine.ExecuteStep(callCtx, *action.Step, action.Ground)
	case "observe":
		if action.Observation != nil {
			engine, ok := slot.engine.(browsercontract.ObservationEngine)
			if !ok {
				return browsercontract.Result{}, browsercontract.ErrUnsupported
			}
			page, err = engine.Observe(callCtx, *action.Observation)
		} else {
			page, err = slot.engine.Inspect(callCtx)
		}
	case "tab_new", "tab_switch", "tab_close":
		engine, ok := slot.engine.(browsercontract.TabEngine)
		if !ok {
			return browsercontract.Result{}, browsercontract.ErrInvalid
		}
		origin := action.ApprovedOrigin
		if operator == browsercontract.User {
			origin = ""
		}
		switch action.Kind {
		case "tab_new":
			if action.LinkRef != "" {
				observer, ok := slot.engine.(browsercontract.ObservationEngine)
				if !ok {
					return browsercontract.Result{}, browsercontract.ErrUnsupported
				}
				observed, e := observer.Observe(callCtx, browsercontract.Observation{View: "element", Ref: action.LinkRef, Fields: []string{"href"}})
				if e != nil {
					return browsercontract.Result{}, e
				}
				if observed.Details["href"] != action.URL {
					return browsercontract.Result{}, browsercontract.ErrStale
				}
			}
			page, err = engine.NewTab(callCtx, action.URL, origin)
		case "tab_switch":
			page, err = engine.SwitchTab(callCtx, action.TabID, origin)
		case "tab_close":
			page, err = engine.CloseTab(callCtx, action.TabID)
		}
		if err == nil && operator == browsercontract.Assistant && action.Kind != "tab_close" {
			slot.approvedOrigin = origin
		}
	case "navigate":
		page, err = slot.engine.Navigate(callCtx, action.URL)
	case "click", "type":
		if target, ok := slot.engine.(browsercontract.TargetEngine); ok {
			page, err = target.ActTarget(callCtx, action)
		} else if action.Look != "" {
			err = browsercontract.ErrUnsupported
		} else if action.Kind == "click" {
			page, err = slot.engine.Click(callCtx, action.Ref)
		} else {
			page, err = slot.engine.Type(callCtx, action.Ref, action.Text)
		}
	case "back", "forward", "reload":
		engine, ok := slot.engine.(browsercontract.ManualEngine)
		if !ok {
			return browsercontract.Result{}, browsercontract.ErrInvalid
		}
		page, err = engine.NavigateHistory(callCtx, action.Kind)
	case "pointer_click", "scroll":
		page, err = slot.applyManualInput(callCtx, run.Revision, action)
	}
	slot.refreshTabs(callCtx)
	if err != nil {
		logBrowserActionFailure(ctx, run, action, "engine_action", err)
		return browsercontract.Result{}, m.handleEngineError(ctx, run, slot, err)
	}
	if operator == browsercontract.Assistant {
		if err := m.acceptPage(ctx, run, slot, page); err != nil {
			logBrowserActionFailure(ctx, run, action, "accept_page", err)
			slot.engine.ResetReferences()
			return browsercontract.Result{}, afterActionDispatch(action, err)
		}
		slot.authorizationPending = false
	}
	if run.WorkID == "" {
		run.Title = ""
	}
	setLocation(&run, page)
	updated, err := m.save(ctx, run)
	if err != nil {
		return browsercontract.Result{}, afterActionDispatch(action, err)
	}
	if operator == browsercontract.Assistant {
		attachObservationImage(callCtx, slot, &page)
	}
	return browsercontract.Result{Run: slot.snapshot(updated), Page: &page}, nil
}

func afterActionDispatch(a browsercontract.Action, err error) error {
	// A host-confirmed read-only action reached a GET navigation which the
	// document guard stopped before delivery. Its result is known: permission is
	// required. Do not poison later reports as an unknown external write.
	var navigation *browsercontract.NavigationApproval
	if errors.As(err, &navigation) && !errors.Is(err, browsercontract.ErrOutcomeUnknown) &&
		((a.Step != nil && a.Step.Kind == "navigate") || (a.OrdinaryOnly && a.ApprovedTarget != nil && a.ApprovedTarget.Evidence.Classification == "ordinary")) {
		return err
	}

	if a.Kind == "step" || a.Kind == "click" || a.Kind == "type" || a.Kind == "tab_new" || a.Kind == "tab_close" || isPointerAction(a) {
		return errors.Join(browsercontract.ErrOutcomeUnknown, err)
	}
	return err
}

func (m *Manager) handleEngineError(ctx context.Context, run browsercontract.Run, slot *window, err error) error {
	if errors.Is(err, browsercontract.ErrUnavailable) {
		reason := browserExited
		if slot.disconnected != nil {
			select {
			case <-slot.disconnected:
			default:
				// A failed guard transition must still close the window even
				// if the transport itself is intact.
				reason = browsercontract.ErrorCode(err)
			}
		}
		_, saveErr := m.finish(ctx, windowKey{run.SessionID, run.ID}, slot, browsercontract.Interrupted, reason)
		return errors.Join(err, saveErr)
	}
	return err
}

func validAction(a browsercontract.Action, operator browsercontract.Controller) bool {
	if a.Step != nil {
		return operator == browsercontract.Assistant && a.Kind == "step" && a.Step.Valid()
	}
	if operator != browsercontract.Assistant && operator != browsercontract.User {
		return false
	}
	if operator == browsercontract.User && a.Revision < 1 || operator == browsercontract.Assistant && a.Revision != 0 {
		return false
	}
	if operator == browsercontract.User && a.ApprovedOrigin != "" {
		return false
	}
	if isPointerAction(a) {
		return operator == browsercontract.User && a.URL == "" && a.Ref == "" && a.Text == "" && validRef(a.FrameID) &&
			a.X != nil && a.Y != nil && *a.X >= 0 && *a.Y >= 0 &&
			a.DeltaX >= -4096 && a.DeltaX <= 4096 && a.DeltaY >= -4096 && a.DeltaY <= 4096 &&
			(a.Kind == "scroll") == (a.DeltaX != 0 || a.DeltaY != 0)
	}
	if a.FrameID != "" || a.X != nil || a.Y != nil || a.DeltaX != 0 || a.DeltaY != 0 {
		return false
	}
	if a.Look != "" || a.Within != "" {
		if operator != browsercontract.Assistant || (a.Kind != "click" && a.Kind != "type") || len(a.Look) > 2000 || !utf8.ValidString(a.Look) || strings.ContainsRune(a.Look, 0) || (a.Within != "" && (!validRef(a.Within) || a.Look == "")) {
			return false
		}
	}
	if a.Kind == "tab_switch" || a.Kind == "tab_close" {
		return validRef(a.TabID) && a.URL == "" && a.Ref == "" && a.Text == ""
	}
	if a.TabID != "" {
		return false
	}
	switch a.Kind {
	case "tab_new":
		return (validURL(a.URL) || a.URL == "about:blank" || (operator == browsercontract.User && a.URL == "")) && a.Ref == "" && a.Text == ""
	case "navigate":
		return validURL(a.URL) && a.Ref == "" && a.Text == ""
	case "observe", "close":
		return a.URL == "" && a.Ref == "" && a.Text == ""
	case "takeover", "return", "back", "forward", "reload":
		return operator == browsercontract.User && a.URL == "" && a.Ref == "" && a.Text == ""
	case "click":
		return a.URL == "" && (validRef(a.Ref) || (a.Ref == "" && strings.TrimSpace(a.Look) != "")) && a.Text == ""
	case "type":
		return a.URL == "" && (validRef(a.Ref) || (a.Ref == "" && strings.TrimSpace(a.Look) != "")) && len(a.Text) <= 8192 &&
			utf8.ValidString(a.Text) && !strings.ContainsRune(a.Text, 0)

	}
	return false
}

func isPointerAction(a browsercontract.Action) bool {
	return a.Kind == "pointer_click" || a.Kind == "scroll"
}

func validRef(ref string) bool {
	return len(ref) > 0 && len(ref) <= 128 && strings.TrimSpace(ref) == ref
}
