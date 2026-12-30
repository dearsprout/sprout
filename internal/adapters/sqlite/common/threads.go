package common

import (
	"context"
	"encoding/json"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
)

// Called only from CommitRun, under its lease, owner and journal sequence fence.
func commitThread(ctx context.Context, tx *Tx, owner, id string, cp agent.Checkpoint, u agent.ThreadUpdate) error {
	if u.ID == "" || cp.Model == "" || cp.Runtime == "" || cp.Runtime == "builtin" {
		return agent.ErrContract
	}
	if u.Create {
		var key string
		if err := tx.QueryRowContext(ctx, "SELECT coalesce(session_id,'') FROM active_work_items WHERE work_id=?", owner).Scan(&key); err != nil {
			return err
		}
		if u.Key != "" {
			if key != u.Key || id != owner {
				return agent.ErrContract
			}
			if _, err := tx.ExecContext(ctx, `UPDATE external_threads SET is_bound=0 WHERE session_id=?1 AND runtime_id=?2 AND is_bound=1
    AND (run_id=?3 OR NOT EXISTS(SELECT 1 FROM active_work_items w WHERE w.work_id=run_id AND w.status IN ('queued','running')))`, key, cp.Runtime, id); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO external_threads(runtime_id,model_id,thread_id,session_id,run_id,is_bound) VALUES(?,?,?,?,?,?)`, cp.Runtime, cp.Model, u.ID, key, id, u.Key != "")
		return err
	}
	if u.Key == "" {
		return nil
	}
	var position any
	if u.Position != nil {
		raw, err := json.Marshal(u.Position)
		if err != nil {
			return err
		}
		position = string(raw)
	}
	result, err := tx.ExecContext(ctx, `UPDATE external_threads SET run_id=?1,checkpoint_json=coalesce(?2,checkpoint_json),updated_at=utc_now()
 WHERE runtime_id=?3 AND model_id=?4 AND thread_id=?5 AND session_id=?6 AND is_bound=1 AND
 (run_id=?1 OR (?2 IS NULL AND EXISTS (SELECT 1 FROM active_work_items w WHERE w.work_id=run_id AND w.status='completed')))`, id, position, cp.Runtime, cp.Model, u.ID, u.Key)
	if err == nil && Affected(result) != 1 {
		return job.ErrLease
	}
	return err
}
