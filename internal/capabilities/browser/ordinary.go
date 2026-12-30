package browser

import "github.com/dearsprout/sprout/internal/shared/dom"

import (
	"context"
	contract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

// InspectAction resolves and describes a target without executing the action.
func (m *Manager) InspectAction(ctx context.Context, session, id string, action contract.Action) (dom.PreparedTarget, error) {
	run, slot, err := m.lockWindow(ctx, session, id)
	if err != nil {
		return dom.PreparedTarget{}, err
	}
	defer slot.mu.Unlock()
	if run.Controller != contract.Assistant || run.Status != contract.Ready {
		return dom.PreparedTarget{}, contract.ErrControl
	}
	checker, ok := slot.engine.(contract.ApprovalInspector)
	if !ok {
		return dom.PreparedTarget{}, contract.ErrUnsupported
	}
	return checker.InspectAction(ctx, action)
}
