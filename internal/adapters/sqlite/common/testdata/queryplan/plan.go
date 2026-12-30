// Package queryplan checks hot read paths against a freshly migrated database.
package queryplan

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
)

func Checker(t *testing.T) func(string, string, ...any) {
	t.Helper()
	db, err := common.Open(t.Context(), filepath.Join(t.TempDir(), "plan.db"), &common.Policies{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if err = db.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	return func(want, query string, args ...any) {
		t.Helper()
		rows, err := db.Pool.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+query, args...)
		if err != nil {
			t.Fatal(err)
		}
		lines, err := common.CollectRows(rows, func(row common.Scanner) (string, error) {
			var line string
			var id, parent, unused int
			err := row.Scan(&id, &parent, &unused, &line)
			return line, err
		})
		if err != nil {
			t.Fatal(err)
		}
		plan := strings.Join(lines, " | ")
		t.Log(plan)
		if !strings.Contains(plan, want) || strings.Contains(plan, "TEMP B-TREE") {
			t.Errorf("expected %q without a temporary sort", want)
		}
	}
}
