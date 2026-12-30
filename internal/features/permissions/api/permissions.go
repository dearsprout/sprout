package api

import (
	"context"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

type PermissionService interface {
	PermissionSnapshot(context.Context) (permissions.Snapshot, error)
	PermissionInventory(context.Context, permissions.Category) (permissions.Inventory, error)
	SetPermissionDefaults(context.Context, permissions.DefaultsChange) error
	SetWebsitePermission(context.Context, string, permissions.RuleChange) error
	SetExecPermission(context.Context, permissions.RuleChange) error
	ResetPermissionPolicy(context.Context, int64) error
	Approvals(context.Context, string, string, int) (permissions.ApprovalList, error)
	DecideApproval(context.Context, string, permissions.Decision) (permissions.Approval, error)
}

type DynamicPermissionService interface {
	SetDynamicPublicSearchPermission(context.Context, string, string, permissions.RuleChange) error
}
