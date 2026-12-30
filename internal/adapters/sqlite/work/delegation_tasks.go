package work

import (
	"context"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	delegationdata "github.com/dearsprout/sprout/internal/features/delegation/contract"
)

// The recipient owns the task. A follow-up can have a different parent.
// Rank IDs before reading reports. A detail lookup bypasses the history window
// but uses the same ownership predicate and never loads the run transcript.
func (s *WorkStore) DelegationTasks(ctx context.Context, q delegationdata.TaskQuery) ([]delegationdata.TaskRecord, error) {
	rows, err := s.Pool.QueryContext(ctx, `WITH owned AS (
 SELECT w.work_id,coalesce(w.metadata_json->>'delegationTaskId',w.work_id) AS task_id,
 row_number() OVER (PARTITION BY coalesce(w.metadata_json->>'delegationTaskId',w.work_id) ORDER BY w.rowid DESC) AS latest,w.terminalized_at, w.updated_at,
   COALESCE(w.metadata_json->>'delegationTitle','') AS title,
   w.status IN ('queued','running') OR
   (w.status='completed' AND w.metadata_json->>'delegationRole' IS 'app_builder' AND
   CASE WHEN json_valid(w.terminal_detail) THEN w.terminal_detail->>'status' IS 'needs_user_input' ELSE 0 END) OR (
     COALESCE(w.terminal_reason LIKE 'browser_report_needs_input%',0) AND EXISTS (
       SELECT 1 FROM active_browser_runs b WHERE b.work_id=w.work_id AND b.session_id=w.session_id
       AND b.status IN ('waiting_for_user','ready') AND b.expires_at>utc_now()
     )
   ) AS active
 FROM active_work_items w JOIN active_work_items p
   ON p.work_id=(w.metadata_json->>'delegationRecipientId') AND p.session_id=w.session_id
 WHERE w.session_id=?1 AND w.kind='subagent' AND (?3='' OR coalesce(w.metadata_json->>'delegationTaskId',w.work_id)=?3)
   AND COALESCE(w.metadata_json->>'backgroundSilent',0)=0 AND COALESCE(w.metadata_json->>'scheduled',0)=0
   AND COALESCE(p.metadata_json->>'backgroundSilent',0)=0 AND COALESCE(p.metadata_json->>'scheduled',0)=0
   AND ((?2='' AND p.kind='chat' AND w.metadata_json->>'delegationDepth'=1
        AND COALESCE(p.metadata_json->>'delegationContinuation',0)=0 AND COALESCE(p.metadata_json->>'onboardingPhase','')='')
     OR (?2<>'' AND p.kind='subagent' AND p.work_id=?2 AND w.metadata_json->>'delegationDepth'=2))
), ranked AS (
 SELECT *,row_number() OVER (PARTITION BY active ORDER BY terminalized_at DESC,updated_at DESC,work_id DESC) AS position
 FROM owned WHERE latest=1
)
SELECT w.work_id,r.task_id,r.title,
 CASE WHEN ?3<>'' THEN COALESCE(w.metadata_json->>'text','') ELSE '' END,
 COALESCE(w.terminal_detail,''),COALESCE(w.terminal_reason,''),COALESCE(x.approval_expires_at>utc_now() AND NOT EXISTS (
  SELECT 1 FROM work_records q WHERE q.work_id=w.work_id AND q.domain='voice_question'
 ),0),
 w.created_at,MAX(w.updated_at,COALESCE((SELECT i.accepted_at FROM work_inputs i WHERE i.work_id=w.work_id ORDER BY i.input_seq DESC LIMIT 1),w.updated_at)),
 w.terminalized_at,cp.updated_at,`+common.ProgressColumns+`
FROM ranked r JOIN active_work_items w USING(work_id) JOIN work_executions x USING(work_id)
LEFT JOIN restart_checkpoints cp ON cp.agent_id=w.agent_id AND cp.work_id=w.work_id
WHERE ?3<>'' OR r.active OR r.position<=?4
ORDER BY r.active DESC,r.position`, q.SessionID, q.CoordinatorID, q.ID, q.FinishedLimit)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (delegationdata.TaskRecord, error) {
		var runID string
		var t delegationdata.TaskRecord
		var checkpointAt *time.Time
		var step common.ProgressRow
		err := row.Scan(step.ScanAfter(&runID, &t.ID, &t.Title, &t.Text, &t.Result, &t.Error, &t.AwaitingApproval,
			common.TimeInto(&t.CreatedAt), common.TimeInto(&t.UpdatedAt), common.NullableTimeInto(&t.FinishedAt), common.NullableTimeInto(&checkpointAt))...)
		t.State, t.Role, t.Phase = step.State, step.Role, step.Phase
		t.Progress = step.Resolve(runID, &s.LiveProgress)
		if at := t.Progress.Current.Last; at.After(t.UpdatedAt) {
			t.UpdatedAt = at
		}
		// The restart cursor advances on each committed step. Lease heartbeats
		// alone do not indicate progress and must not refresh the timestamp.
		if checkpointAt != nil && checkpointAt.After(t.UpdatedAt) {
			t.UpdatedAt = *checkpointAt
		}
		return t, err
	})
}
