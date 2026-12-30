package transaction

import (
	"context"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
)

const ScheduledRecoveryTables = `job_runs r
	JOIN jobs j USING(job_id) JOIN active_job_inputs i USING(job_id)`

// Deadlines are exclusive UTC instants. A finished one-off or finite plan
// leaves next_run_at at the last occurrence, not at a future deadline.
const ScheduledRecoveryDeadline = `min(
	strftime('%Y-%m-%d %H:%M:%S',substr(r.scheduled_at,1,19),'+1 hour') || substr(r.scheduled_at,20),
	coalesce(CASE WHEN i.status IN ('scheduled','paused') THEN j.next_run_at END,'9999'),
	coalesce(i.delivery_expires_at,'9999'),
	coalesce(r.endpoint_expires_at,'9999'))`

func ExpireScheduledRecoveries(ctx context.Context, tx *common.Tx, now time.Time) error {
	rows, err := tx.QueryContext(ctx, `SELECT w.work_id,w.agent_id,w.session_id,r.error_text
		FROM `+ScheduledRecoveryTables+` JOIN active_work_items w ON w.work_id=r.request_id
		WHERE w.status='queued' AND w.phase='schedule_recovery' AND r.status='queued'
		AND `+ScheduledRecoveryDeadline+`<=?1`, common.TimeBind(now))
	if err != nil {
		return err
	}
	type expired struct{ id, agent, session, reason string }
	items, err := common.CollectRows(rows, func(row common.Scanner) (expired, error) {
		var e expired
		err := row.Scan(&e.id, &e.agent, &e.session, &e.reason)
		return e, err
	})
	if err != nil {
		return err
	}
	for _, e := range items {
		if err := Terminalize(ctx, tx, e.id, e.agent, "failed", "", e.reason); err != nil {
			return err
		}
		if err := AppendEvent(ctx, tx, e.session, e.id, "work.failed", e.reason, "", nil); err != nil {
			return err
		}
	}
	return nil
}
