package browser

import (
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common/testdata/queryplan"
)

func TestGlobalBrowserPlans(t *testing.T) {
	check := queryplan.Checker(t)
	check("browser_runs_by_global_page", historyQuery+historyOrder, true, 101)
	check("browser_runs_by_global_page", historyQuery+historyBefore+historyOrder, false, "2026-12-01", "session", "run", 101)
}
