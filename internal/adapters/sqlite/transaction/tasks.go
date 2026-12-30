package transaction

import (
	"context"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const TaskSelect = `SELECT j.job_id,i.session_id,i.title,i.summary,i.body,j.next_run_at,i.interval_seconds,
	CASE WHEN j.schedule_kind='cron' THEN j.schedule_expression ELSE '' END,j.time_zone,i.kind,
	CASE WHEN i.status='done' AND i.kind='followup' THEN COALESCE((COALESCE((
		SELECT r.status FROM job_runs r WHERE r.job_id=j.job_id AND r.status IN ('queued','running')
		ORDER BY r.scheduled_at DESC,r.job_run_id DESC LIMIT 1
	    ),CASE WHEN EXISTS (SELECT 1 FROM deliveries o WHERE o.job_id=j.job_id AND o.status='pending') THEN 'pending_delivery' END,(
		SELECT COALESCE(
			(SELECT o.status FROM deliveries o WHERE o.delivery_id=r.job_run_id),
			r.status)
		FROM job_runs r WHERE r.job_id=j.job_id
		ORDER BY COALESCE(r.finished_at,r.started_at,r.scheduled_at) DESC,r.job_run_id DESC LIMIT 1
	    ))),i.status)
	     WHEN i.status='done' AND EXISTS (SELECT 1 FROM deliveries o WHERE o.job_id=j.job_id AND o.status='pending') THEN 'pending_delivery'
	     WHEN i.status='done' AND EXISTS (SELECT 1 FROM deliveries o WHERE o.job_id=j.job_id AND o.status='delivered') THEN 'delivered'
	     ELSE i.status END,
	CASE WHEN i.status IN ('scheduled','paused') OR i.status='done' AND lim.max_runs IS NOT NULL
	     THEN COALESCE((COALESCE((
		SELECT r.status FROM job_runs r WHERE r.job_id=j.job_id AND r.status IN ('queued','running')
		ORDER BY r.scheduled_at DESC,r.job_run_id DESC LIMIT 1
	    ),CASE WHEN EXISTS (SELECT 1 FROM deliveries o WHERE o.job_id=j.job_id AND o.status='pending') THEN 'pending_delivery' END,(
		SELECT COALESCE(
			(SELECT o.status FROM deliveries o WHERE o.delivery_id=r.job_run_id),
			r.status)
		FROM job_runs r WHERE r.job_id=j.job_id
		ORDER BY COALESCE(r.finished_at,r.started_at,r.scheduled_at) DESC,r.job_run_id DESC LIMIT 1
	    ))),'') ELSE '' END,
	COALESCE(x.input_message_id,''),COALESCE(lim.max_runs,0),
	CASE WHEN lim.max_runs IS NULL THEN 0 ELSE (` + ScheduledRunCount + `j.job_id) END,i.archived_at,i.is_public_research,i.delivery_expires_at
	FROM jobs j JOIN active_job_inputs i USING(job_id)
	LEFT JOIN job_run_limits lim USING(job_id)
	LEFT JOIN active_work_items creator ON creator.work_id=i.created_by_work_id AND creator.session_id=i.session_id
	LEFT JOIN work_executions x ON x.work_id=creator.work_id
`

func ScanTask(row common.Scanner) (schedulesdata.Task, error) {
	var task schedulesdata.Task
	err := row.Scan(&task.ID, &task.SessionID, &task.Title, &task.Summary, &task.Text, common.TimeInto(&task.Due), &task.Interval, &task.Cron,
		&task.TimeZone, &task.Mode, &task.State, &task.RunState, &task.SourceMessageID, &task.MaxRuns, &task.ScheduledRuns, common.NullableTimeInto(&task.ArchivedAt), &task.PublicResearch, common.NullableTimeInto(&task.DeliveryDeadline))
	return task, err
}

func InsertTask(ctx context.Context, tx *common.Tx, t schedulesdata.Task) error {
	if t.CreatedByWorkID != "" {
		var owned bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM active_work_items WHERE work_id=?1 AND session_id=?2)`,
			t.CreatedByWorkID, t.SessionID).Scan(&owned); err != nil {
			return err
		}
		if !owned {
			return recorderr.ErrNotFound
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO jobs(job_id,schedule_kind,schedule_expression,time_zone,next_run_at,is_enabled)
		VALUES(?1,?2,?3,?4,?5,?6)`, t.ID, tx.Rules.Schedules.Kind(t), t.Cron, t.TimeZone, common.TimeBind(t.Due), t.State == "scheduled"); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO job_inputs(job_id,session_id,body,interval_seconds,status,kind,created_by_work_id,is_public_research,delivery_expires_at,title,summary)
		VALUES(?1,?2,?3,?4,?5,COALESCE(NULLIF(?6,''),'reminder'),NULLIF(?7,''),?8,?9,?10,?11)`,
		t.ID, t.SessionID, t.Text, t.Interval, t.State, t.Mode, t.CreatedByWorkID, t.PublicResearch, common.TimeBind(t.DeliveryDeadline), t.Title, t.Summary)
	if err != nil || t.MaxRuns == 0 {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO job_run_limits(job_id,max_runs) VALUES(?1,?2)`, t.ID, t.MaxRuns)
	return err
}
