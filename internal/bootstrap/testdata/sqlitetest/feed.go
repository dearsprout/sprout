package sqlitetest

import (
	"encoding/json"
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
)

func LeaseFeed(t *testing.T, store *sqlite.Store, run feeddata.Run) workdata.Work {
	t.Helper()
	ctx := t.Context()
	Require(t, store.Write(ctx, func(tx *common.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE work_items SET status='running',lease_owner_id='feed-test' WHERE work_id=?1`, run.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE work_executions SET generation=1,lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '+1 minute') || '000000+00:00') WHERE work_id=?1`, run.ID); err != nil {
			return err
		}
		return transaction.StartFeedRun(ctx, tx, run.ID)
	}))
	work, err := store.WorkByID(ctx, run.SessionID, run.ID)
	Require(t, err)
	return work
}

func SaveScopedEditorialCheckpoint(t *testing.T, store *sqlite.Store, work workdata.Work, plan feeddata.Plan, fields map[string]any) {
	t.Helper()
	encodedPlan, err := json.Marshal(plan)
	Require(t, err)
	fields["version"], fields["written"] = feeddata.DeskVersion, true
	checkpoint, err := json.Marshal(map[string]any{"version": 1, "messages": []agent.Item{agent.Text("user", string(encodedPlan))}, "feed": fields})
	Require(t, err)
	Require(t, CommitFixture(store, t.Context(), work, checkpoint))
}
