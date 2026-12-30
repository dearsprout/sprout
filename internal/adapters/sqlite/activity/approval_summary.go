package activity

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	data "github.com/dearsprout/sprout/internal/features/activity/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

// Approval cards take priority over ordinary activity summaries.
func claimApprovalSummary(ctx context.Context, tx *common.Tx, task *data.Observation, lease time.Duration) error {
	var session string
	a := &task.Approval
	err := tx.QueryRowContext(ctx, `SELECT a.approval_id,a.work_id,a.session_id,a.category,a.origin,a.summary
 FROM approval_summaries q JOIN active_approvals a USING(approval_id)
 JOIN active_sessions s ON s.session_id=a.session_id AND s.archived_at IS NULL
 WHERE q.attempt_count<2 AND (q.lease_expires_at IS NULL OR q.lease_expires_at<=utc_now())
 AND a.title IS NULL AND a.explanation IS NULL
 ORDER BY a.created_at DESC,a.approval_id DESC LIMIT 1`).Scan(&a.ID, &task.RootID, &session, &a.Category, &a.Origin, &a.Summary)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// Only actual user messages admitted to this work or its originating
	// conversation before this action. Never read the assistant's rationale.
	err = tx.QueryRowContext(ctx, transaction.ApprovalLineage+`, inputs AS (
 SELECT m.event_seq FROM lineage l JOIN work_executions x ON x.work_id=l.id
 JOIN active_messages m ON m.message_id=x.input_message_id
 UNION ALL SELECT r.event_seq FROM lineage l JOIN run_events r ON r.work_id=l.id AND r.kind='message.created'
 UNION ALL SELECT m.event_seq FROM work_records r JOIN active_messages m ON m.message_id=r.payload_json->>'message'
 WHERE r.work_id=?1 AND r.domain GLOB 'voice_answer:*'
 )
 SELECT coalesce((SELECT m.body FROM inputs i JOIN active_messages m USING(event_seq)
 JOIN chat_events e USING(event_seq) JOIN active_session_events se USING(event_seq)
 WHERE se.session_id=?2 AND m.role='user' AND e.visibility='visible' AND e.kind='message'
 AND e.created_at<=(SELECT created_at FROM active_approvals WHERE approval_id=?3) AND `+transaction.ForegroundMessage+`
 ORDER BY i.event_seq DESC LIMIT 1),''),
 coalesce((SELECT nullif(w.metadata_json->>'delegationTitle','') FROM active_work_items w WHERE w.work_id=?1),
 (SELECT t.presentation_json->>'name' FROM lineage l JOIN active_activity_threads t ON t.thread_id=l.id
 WHERE t.session_id=?2 ORDER BY l.depth LIMIT 1),'')`, task.RootID, session, a.ID).Scan(&a.Request, &a.Task)
	if err != nil {
		return err
	}
	// Charge before inference. A cancelled or crashed attempt counts, and
	// even a format failure waits for the lease interval before retrying.
	task.Kind, task.Token = data.ApprovalSummary, record.NewID()
	_, err = tx.ExecContext(ctx, `UPDATE approval_summaries SET attempt_count=attempt_count+1,lease_token=?,lease_expires_at=? WHERE approval_id=?`,
		task.Token, common.TimeBind(time.Now().Add(lease)), a.ID)
	return err
}

func finishApprovalSummary(ctx context.Context, tx *common.Tx, task data.Observation, summary *data.Summary) error {
	if summary == nil {
		return nil
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM approval_summaries WHERE approval_id=? AND lease_token=? AND lease_expires_at>utc_now()`, task.Approval.ID, task.Token)
	if err != nil {
		return err
	}
	if common.Affected(res) != 1 {
		return record.ErrConflict
	}
	// The decision can settle during inference. Publish its current snapshot
	// without touching the revision, timestamps, grant or notification queue.
	a, err := transaction.ScanApproval(tx.QueryRowContext(ctx, `UPDATE approvals SET title=nullif(?,''),explanation=?
 WHERE approval_id=? AND title IS NULL AND explanation IS NULL RETURNING `+transaction.ApprovalFields, summary.Title, summary.Explanation, task.Approval.ID))
	if err != nil {
		return err
	}
	return transaction.AppendApprovalEvent(ctx, tx, a)
}
