package work

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
)

func TestWorkQueryPlans(t *testing.T) {
	ctx := t.Context()
	db, err := common.Open(ctx, filepath.Join(t.TempDir(), "plans.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, q, index string
		args           []any
	}{
		{"claim", claimQuery, "work_items_by_ready_queue", []any{transaction.BrowserWaitPhase}},
		{"list", listQuery, "work_items_by_session_creation", []any{"session"}},
		{"session", byIDQuery, "sqlite_autoindex_work_items_1", []any{"session", "id"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := db.Pool.QueryContext(ctx, "EXPLAIN QUERY PLAN "+tc.q, tc.args...)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var found bool
			for rows.Next() {
				var id, parent, aux int
				var plan string
				if err := rows.Scan(&id, &parent, &aux, &plan); err != nil {
					t.Fatal(err)
				}
				t.Log(plan)
				if strings.HasPrefix(plan, "SEARCH ") && strings.Contains(plan, tc.index+" ") {
					found = true
				}
				if plan == "SCAN t" || plan == "SCAN x" || plan == "SCAN w" {
					t.Errorf("unindexed work lookup: %s", plan)
				}
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			if !found {
				t.Errorf("missing %s", tc.index)
			}
		})
	}
}
