package activity

import (
	"context"
	"database/sql"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"time"
)

const activityTitleSignal = `CASE
	WHEN w.kind='chat' AND w.phase='execute' THEN COALESCE(x.activity_kind,'')
	WHEN w.kind='research' THEN 'checking_followup'
	WHEN w.kind='subagent' THEN 'delegated_work'
	ELSE '' END`

// ActivityTitleTargets exposes only the current, bounded set of leased work phases.
func (s *ActivityStore) ActivityTitleTargets(ctx context.Context) ([]activitydata.ActivityTitleTarget, error) {
	rows, err := s.Pool.QueryContext(ctx, `SELECT w.work_id, w.lease_owner_id, x.generation, w.updated_at, `+activityTitleSignal+`,
		COALESCE(x.activity_title,''), w.updated_at <= (strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00')
		FROM active_work_items w JOIN work_executions x USING(work_id)
		WHERE w.status='running' AND w.lease_owner_id IS NOT NULL AND x.lease_expires_at>utc_now() AND NOT is_silent_work(w.kind) AND COALESCE(json_extract(w.metadata_json,'$.backgroundSilent'),0)=0
		ORDER BY w.priority DESC, w.created_at, w.work_id LIMIT 8`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var targets []activitydata.ActivityTitleTarget
	for rows.Next() {
		var target activitydata.ActivityTitleTarget
		if err := rows.Scan(&target.WorkID, &target.Owner, &target.Generation, common.TimeInto(&target.ChangedAt), &target.Activity,
			&target.PreviousTitle, &target.Stable); err != nil {
			return nil, err
		}
		targets = append(targets, target)
	}
	return targets, rows.Err()
}

// SetActivityTitle publishes a title only for the same work, lease and phase
// that supplied the input to the monitor.
func (s *ActivityStore) SetActivityTitle(ctx context.Context, target activitydata.ActivityTitleTarget, title string) error {
	if !activitydata.ValidActivityTitle(title) || target.Activity.TitleContext() == "" {
		return recorderr.ErrInvalid
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		var id string
		err := tx.QueryRowContext(ctx, `WITH live AS (
			SELECT w.work_id FROM active_work_items w JOIN work_executions x USING(work_id)
			WHERE w.work_id=?1 AND w.lease_owner_id=?2 AND x.generation=?3 AND w.updated_at=?4
				AND w.status='running' AND x.lease_expires_at>utc_now() AND `+activityTitleSignal+`=?5
		)
		UPDATE work_executions AS x SET activity_title=?6, activity_title_source_at=?4,
			activity_title_at=CASE WHEN x.activity_title=?6 AND x.activity_title_source_at=?4
				THEN x.activity_title_at ELSE ?7 END
		FROM live WHERE x.work_id=live.work_id RETURNING work_id`, target.WorkID, target.Owner, target.Generation, common.TimeBind(target.ChangedAt), target.Activity, title, common.TimeBind(time.Now().UTC())).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return job.ErrLease
		}
		return err
	})
}
