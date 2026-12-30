package activity

import (
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common/testdata/queryplan"
)

func TestGlobalActivityPlans(t *testing.T) {
	check := queryplan.Checker(t)
	check("activity_threads_by_global_page", activityPage, "2026-12-01", "thread", 31)
	check("SEARCH e USING INTEGER PRIMARY KEY", panelEvents, 42)
	check("approvals_by_deadline", "SELECT EXISTS(SELECT 1"+dueApprovals+")")
}
