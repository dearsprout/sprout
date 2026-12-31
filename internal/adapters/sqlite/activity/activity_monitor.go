package activity

import (
	"context"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job/progress"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

var activityTree = `WITH RECURSIVE tree AS (
 SELECT w.*,0 AS depth FROM active_work_items w WHERE work_id=?1
 UNION ALL SELECT w.*,t.depth+1 FROM active_work_items w JOIN tree t ON w.parent_work_id=t.work_id AND w.session_id=t.session_id
 WHERE t.depth<16 AND NOT is_silent_work(w.kind) AND COALESCE(json_extract(w.metadata_json,'$.backgroundSilent'),0)=0 AND w.kind IN ` + common.ActivityKinds + `
 ) `

func ReadActivitySource(ctx context.Context, tx *common.Tx, id string) (activitydata.Snapshot, error) {
	out := activitydata.Snapshot{RootID: id, Works: []activitydata.Work{}, Tools: []activitydata.Tool{}}
	rows, err := tx.QueryContext(ctx, activityTree+`SELECT w.work_id,COALESCE(parent_work_id,''),session_id,agent_id,CASE WHEN metadata_json->'delegationContinuation'='true' OR COALESCE(metadata_json->>'connectorContinuation','')<>'' THEN 'continuation' ELSE kind END,status,
 COALESCE(metadata_json->>'delegationTaskId',''),COALESCE(metadata_json->>'delegationTitle',''),COALESCE((
 SELECT i.title FROM job_runs r JOIN active_job_inputs i USING(job_id)
 WHERE r.request_id=w.work_id AND i.session_id=w.session_id),metadata_json->>'text',''),COALESCE(terminal_detail,''),COALESCE(terminal_reason,''),w.created_at,w.updated_at,COALESCE(metadata_json->'activityStopped'='true',false),
 COALESCE(terminal_reason LIKE 'browser_report_needs_input%',0) AND EXISTS(
 SELECT 1 FROM active_browser_runs b WHERE b.work_id=w.work_id AND b.session_id=w.session_id
 AND b.status IN ('waiting_for_user','ready') AND b.expires_at>utc_now())
 ,`+common.ProgressColumns+` FROM tree w JOIN work_executions x USING(work_id) ORDER BY depth,w.created_at,w.work_id`, id)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var w activitydata.Work
		var created, updated time.Time
		var sid string
		var row common.ProgressRow
		if err = rows.Scan(row.ScanAfter(&w.ID, &w.Parent, &sid, &w.Agent, &w.Kind, &w.State, &w.ResumedTaskID, &w.DelegationTitle, &w.Text, &w.Result, &w.Error, common.TimeInto(&created), common.TimeInto(&updated), &w.StopRequested, &w.AwaitingInput)...); err != nil {
			rows.Close()
			return out, err
		}
		step := row.Resolve(w.ID, nil).Current
		w.Current = workdata.PublicStep(step, tx.Rules.Activity.Displays[step.Tool])
		if w.AwaitingInput {
			w.Current = workdata.PublicStep(progress.Step{Kind: progress.Input, Started: updated, Last: updated}, tx.Rules.Activity.Displays[""])
		}
		out.SessionID = sid
		w.Created = created.UTC().Format(time.RFC3339Nano)
		w.Updated = updated.UTC().Format(time.RFC3339Nano)
		out.Works = append(out.Works, w)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	if len(out.Works) == 0 {
		return out, recorderr.ErrNotFound
	}
	if out.Works[0].StopRequested {
		for i := range out.Works {
			if out.Works[i].AwaitingInput {
				out.Works[i].Current = nil
			}
			out.Works[i].AwaitingInput = false
		}
	}
	rows, err = tx.QueryContext(ctx, activityTree+`SELECT c.tool_execution_id,t.work_id,c.tool_name,COALESCE(c.raw_arguments,''),COALESCE(NULLIF(o.output_text,''),o.error_text,''),COALESCE(o.status,c.status),o.tool_output_seq IS NOT NULL,c.created_at
 FROM tree t JOIN chat_events e ON e.request_id=t.work_id JOIN tool_calls c USING(event_seq)
 LEFT JOIN tool_outputs o ON o.event_seq=(SELECT latest.event_seq FROM tool_outputs latest WHERE latest.tool_execution_id=c.tool_execution_id ORDER BY latest.event_seq DESC LIMIT 1)
 ORDER BY c.event_seq`, id)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var t activitydata.Tool
		var at time.Time
		if err = rows.Scan(&t.ID, &t.WorkID, &t.Name, &t.Arguments, &t.Output, &t.Status, &t.HasOutput, common.TimeInto(&at)); err != nil {
			return out, err
		}
		if tx.Rules.Activity.Displays[t.Name].HideActivity {
			continue
		}
		if strings.HasPrefix(t.Name, "memory.") && t.Name != "memory.search" && t.Name != "memory.get" {
			continue
		}
		t.Created = at.UTC().Format(time.RFC3339Nano)
		out.Tools = append(out.Tools, t)
	}
	return out, rows.Err()
}

func (s *ActivityStore) StopActivity(ctx context.Context, id string) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		return StopActivityTx(ctx, tx, id)
	})
}

// A reply may still be in its first inference, before any tool creates an activity.
func StopActivityTx(ctx context.Context, tx *common.Tx, id string) error {
	var root string
	if err := tx.QueryRowContext(ctx, `SELECT thread_id FROM active_activity_threads WHERE thread_id=?1
        UNION ALL SELECT work_id FROM active_work_items WHERE work_id=?1 AND kind='chat'
        AND parent_work_id IS NULL AND status IN ('running','queued')
        AND COALESCE(metadata_json->>'onboardingPhase','')=''
        AND COALESCE(metadata_json->>'scheduled',0)=0
        AND COALESCE(metadata_json->>'backgroundSilent',0)=0
        AND COALESCE(metadata_json->>'delegationContinuation',0)=0 LIMIT 1`, id).Scan(&root); err != nil {
		return transaction.Missing(err)
	}
	snap, err := ReadActivitySource(ctx, tx, root)
	if err != nil {
		return err
	}
	active := false
	for _, w := range snap.Works {
		active = active || w.Active() || w.AwaitingInput
	}
	if !active {
		return nil
	}
	// Suppress a new main-thread continuation when stopping already-delegated work.
	if _, err = tx.ExecContext(ctx, `UPDATE work_items SET metadata_json=json_set(metadata_json,'$.activityStopped',json('true')) WHERE work_id=?1`, root); err != nil {
		return err
	}
	if err = transaction.CancelWork(ctx, tx, root); err != nil {
		return err
	}
	for i := len(snap.Works) - 1; i >= 0; i-- {
		if err := transaction.CancelWork(ctx, tx, snap.Works[i].ID); err != nil {
			return err
		}
	}
	snap, err = ReadActivitySource(ctx, tx, root)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE activity_monitor_tasks SET lease_token=NULL,lease_expires_at=NULL WHERE work_id=?`, root); err != nil {
		return err
	}
	return ProjectActivity(ctx, tx, snap)
}
