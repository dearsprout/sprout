package browser

import (
	"context"
	contract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	"github.com/dearsprout/sprout/internal/shared/network"
	"log/slog"
	"time"
)

func (m *Manager) navigationPolicy(run contract.Run) contract.NavigationPolicy {
	return func(ctx context.Context, origin string) (bool, error) {
		store := m.navigation
		if store == nil {
			return false, nil
		}
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		return store.BrowserNavigationAllowed(ctx, run.SessionID, run.WorkID, run.ID, origin)
	}
}

func (m *Manager) acceptPage(ctx context.Context, run contract.Run, slot *window, page contract.Page) error {
	if err := checkApprovedPage(page, slot.approvedOrigin); err != nil {
		ok, err := m.navigationPolicy(run)(ctx, network.Origin(page.URL))
		if err != nil {
			return err
		}
		if !ok {
			return contract.ErrBlocked
		}
		slot.approvedOrigin = network.Origin(page.URL)
	}
	return nil
}

// A redirect can complete between actions. Reconcile against the live policy
// before prepareOrigin can restore the old scope or discard the new document.
func (m *Manager) syncAssistantOrigin(ctx context.Context, run contract.Run, slot *window, action *contract.Action) error {
	// Explicit destination changes are authorized by the tool before dispatch.
	// They may leave an unapproved or blank manual page without reading it.
	if action.Kind == "navigate" || action.Kind == "tab_new" || action.Kind == "tab_switch" ||
		(action.Kind == "step" && action.Step != nil && action.Step.Kind == "navigate") {
		return nil
	}
	if !slot.authorizationPending {
		switch action.Kind {
		case "observe", "click", "type", "step":
		default:
			return nil
		}
	}
	if slot.approvedOrigin == "" && !slot.authorizationPending {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, actionTimeout)
	defer cancel()
	address, err := slot.engine.CurrentURL(ctx)
	if err != nil {
		return err
	}
	origin := network.Origin(address)
	if origin == slot.approvedOrigin && !slot.authorizationPending {
		return nil
	}
	slog.InfoContext(ctx, "browser assistant scope revalidation", "after_handoff", slot.authorizationPending, "work_id", run.WorkID, "window_id", run.ID, "action", action.Kind, "expected_origin", slot.approvedOrigin, "actual_origin", origin)
	if origin == "" {
		return contract.ErrPageLoad
	}
	allowed, err := m.navigationPolicy(run)(ctx, origin)
	if err != nil {
		return err
	}
	if !allowed {
		return &contract.NavigationApproval{Origin: origin}
	}
	if err = slot.setApprovedOrigin(ctx, origin); err != nil {
		return err
	}
	slot.approvedOrigin = origin
	slot.authorizationPending = false
	slot.engine.ResetReferences()
	if action.Kind != "observe" {
		return contract.ErrStale
	}
	action.ApprovedOrigin = origin
	return nil
}

func logBrowserActionFailure(ctx context.Context, run contract.Run, action contract.Action, stage string, err error) {
	slog.WarnContext(ctx, "browser action failed", "work_id", run.WorkID, "window_id", run.ID, "action", action.Kind, "stage", stage, "code", contract.ErrorCode(err))
}
