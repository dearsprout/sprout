package approval

import recorderr "github.com/dearsprout/sprout/internal/shared/record"

import (
	"context"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

type ApprovalStore interface {
	GetApproval(context.Context, string, string) (permissions.Approval, error)
	CancelPendingApproval(context.Context, string, string, int64) error
	Approvals(context.Context, string, string, int) (permissions.ApprovalList, error)
	DecideApproval(context.Context, string, permissions.Decision) (permissions.Approval, error)
}
type RuleStore interface {
	PermissionSnapshot(context.Context) (permissions.Snapshot, error)
	PermissionInventory(context.Context, permissions.Category) (permissions.Inventory, error)
	SetPermissionDefaults(context.Context, permissions.DefaultsChange) error
	SetWebsitePermission(context.Context, string, permissions.RuleChange) error
	SetExecPermission(context.Context, permissions.RuleChange) error
	ResetPermissionPolicy(context.Context, int64) error
}
type GrantStore interface {
	BrowserGrants(context.Context, string) (permissions.BrowserGrantList, error)
	RevokeBrowserGrant(context.Context, string, string, int64) error
}
type DynamicStore interface {
	SetDynamicPublicSearchPermission(context.Context, string, string, permissions.RuleChange) error
}

// Management is only given to authenticated product endpoints. It is never
// exposed as a model tool or embedded in the execution-only Authorizer.
type Management struct {
	rules     RuleStore
	approvals ApprovalStore
	grants    GrantStore
	dynamic   DynamicStore
}

func NewManagement(r RuleStore, a ApprovalStore, g GrantStore, d DynamicStore) *Management {
	return &Management{r, a, g, d}
}
func (m *Management) PermissionSnapshot(c context.Context) (permissions.Snapshot, error) {
	if m.rules == nil {
		return permissions.Snapshot{}, recorderr.ErrInvalid
	}
	return m.rules.PermissionSnapshot(c)
}
func (m *Management) PermissionInventory(c context.Context, k permissions.Category) (permissions.Inventory, error) {
	if m.rules == nil || !k.Valid() {
		return permissions.Inventory{}, recorderr.ErrInvalid
	}
	return m.rules.PermissionInventory(c, k)
}
func (m *Management) SetPermissionDefaults(c context.Context, v permissions.DefaultsChange) error {
	if m.rules == nil || !v.Valid() {
		return recorderr.ErrInvalid
	}
	return m.rules.SetPermissionDefaults(c, v)
}
func (m *Management) SetExecPermission(c context.Context, v permissions.RuleChange) error {
	if m.rules == nil || !v.ValidExec() {
		return recorderr.ErrInvalid
	}
	return m.rules.SetExecPermission(c, v)
}
func (m *Management) SetWebsitePermission(c context.Context, id string, v permissions.RuleChange) error {
	if m.rules == nil || id == "" || !v.Valid() {
		return recorderr.ErrInvalid
	}
	return m.rules.SetWebsitePermission(c, id, v)
}
func (m *Management) ResetPermissionPolicy(c context.Context, r int64) error {
	if m.rules == nil || r < 1 {
		return recorderr.ErrInvalid
	}
	return m.rules.ResetPermissionPolicy(c, r)
}
func (m *Management) Approvals(c context.Context, s, b string, n int) (permissions.ApprovalList, error) {
	if m.approvals == nil {
		return permissions.ApprovalList{}, recorderr.ErrInvalid
	}
	return m.approvals.Approvals(c, s, b, n)
}
func (m *Management) DecideApproval(c context.Context, id string, v permissions.Decision) (permissions.Approval, error) {
	if m.approvals == nil || id == "" || v.SessionID == "" || v.Revision < 1 || !permissions.ValidDecision(v.Decision) {
		return permissions.Approval{}, recorderr.ErrInvalid
	}
	return m.approvals.DecideApproval(c, id, v)
}
func (m *Management) BrowserGrants(c context.Context, s string) (permissions.BrowserGrantList, error) {
	if m.grants == nil || s == "" {
		return permissions.BrowserGrantList{}, recorderr.ErrInvalid
	}
	return m.grants.BrowserGrants(c, s)
}
func (m *Management) RevokeBrowserGrant(c context.Context, s, id string, r int64) error {
	if m.grants == nil || s == "" || id == "" || r < 1 {
		return recorderr.ErrInvalid
	}
	return m.grants.RevokeBrowserGrant(c, s, id, r)
}
func (m *Management) SetDynamicPublicSearchPermission(c context.Context, s, id string, v permissions.RuleChange) error {
	if m.dynamic == nil || s == "" || !v.ValidPublicSearch() {
		return recorderr.ErrInvalid
	}
	return m.dynamic.SetDynamicPublicSearchPermission(c, s, id, v)
}

func (m *Management) Get(c context.Context, session, id string) (permissions.Approval, error) {
	if m.approvals == nil || session == "" || id == "" {
		return permissions.Approval{}, recorderr.ErrInvalid
	}
	return m.approvals.GetApproval(c, session, id)
}
func (m *Management) CancelPending(c context.Context, session, id string, revision int64) error {
	if m.approvals == nil || session == "" || id == "" || revision < 1 {
		return recorderr.ErrInvalid
	}
	return m.approvals.CancelPendingApproval(c, session, id, revision)
}
