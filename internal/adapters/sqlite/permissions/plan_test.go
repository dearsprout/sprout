package permissions

import (
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common/testdata/queryplan"
)

func TestGlobalApprovalPlans(t *testing.T) {
	check := queryplan.Checker(t)
	check("approvals_by_pending_page", listedApprovals+pendingApprovals, "2026-12-02")
	check("approvals_by_global_page", listedApprovals+recentApprovals+approvalOrder, "2026-12-02", 31)
	check("approvals_by_global_page", listedApprovals+recentApprovals+olderApprovals+approvalOrder, "2026-12-02", "2026-12-01", "approval", 31)
}
