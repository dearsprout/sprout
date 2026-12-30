package work

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
)

const (
	runItemRetention = 30 * 24 * time.Hour
	runItemBatch     = 128
)

// Select candidates without holding the writer. Ownership, age and all live
// dependencies are checked again inside every bounded deletion transaction.
func (s *WorkStore) PruneRunItems(ctx context.Context, now time.Time) (int64, error) {
	cutoff := now.Add(-runItemRetention)
	var total int64
	var after string
	for {
		rows, err := s.Pool.QueryContext(ctx, `SELECT c.run_id FROM run_cursors c
 CROSS JOIN work_items w ON w.work_id=c.work_id
 WHERE c.run_id>? AND w.status IN ('completed','failed','cancelled') AND w.terminalized_at<?
 AND c.item_seq>coalesce(c.cursor_json->>'PrunedCount',0)+(coalesce(c.cursor_json->>'FinalSeq',0)>0)
 ORDER BY c.run_id LIMIT 128`, after, common.TimeBind(cutoff))
		if err != nil {
			return total, err
		}
		ids, err := common.CollectRows(rows, common.ScanScalar[string])
		if err != nil || len(ids) == 0 {
			return total, err
		}
		for _, id := range ids {
			for {
				n, err := s.pruneRunBatch(ctx, id, cutoff, now)
				if err != nil {
					return total, err
				}
				total += n
				if n < runItemBatch {
					break
				}
			}
			after = id
		}
	}
}

// The checkpoint in work_executions survives normal terminalization. Only a
// recovery owner or an outstanding dependency can still drive that checkpoint.
// Child run IDs are opaque. Every exclusion applies to the whole owning work.
const settledRun = `SELECT c.item_seq,coalesce(c.cursor_json->>'FinalSeq',0),coalesce(c.cursor_json->>'PrunedCount',0)
 FROM run_cursors c JOIN work_items o USING(work_id) JOIN work_executions x USING(work_id)
 WHERE c.run_id=?1 AND o.status IN ('completed','failed','cancelled') AND o.terminalized_at<?2
 AND o.phase='terminal' AND o.lease_owner_id IS NULL AND x.lease_expires_at IS NULL
 AND x.approval_id IS NULL AND x.approval_expires_at IS NULL
 AND c.item_seq=c.cursor_json->>'ItemSeq'
 AND (coalesce(c.cursor_json->>'FinalSeq',0)=0 OR EXISTS(
    SELECT 1 FROM run_items WHERE run_id=c.run_id AND item_seq=c.cursor_json->>'FinalSeq'))
 AND NOT EXISTS(SELECT 1 FROM restart_checkpoints WHERE work_id=o.work_id)
 AND NOT EXISTS(SELECT 1 FROM approvals WHERE work_id=o.work_id AND status IN ('pending','approved'))
 AND NOT EXISTS(SELECT 1 FROM process_receipts WHERE work_id=o.work_id AND
    (status='pending' OR settled_at IS NULL OR
     (status='delivered' AND received_seq>coalesce(x.checkpoint_json->>'processResultSeq',0))))
 AND NOT EXISTS(SELECT 1 FROM process_controls WHERE work_id=o.work_id AND completed_at IS NULL)
 AND NOT EXISTS(SELECT 1 FROM connector_waits WHERE work_id=o.work_id AND expires_at>?3)
 AND NOT EXISTS(SELECT 1 FROM run_cursors r WHERE r.work_id=o.work_id AND (
    r.cursor_json->>'InFlight' IS NOT NULL OR nullif(r.cursor_json->>'ApprovalCall','') IS NOT NULL
    OR EXISTS(SELECT 1 FROM external_threads t WHERE t.run_id=r.run_id AND t.is_bound)
    OR EXISTS(SELECT 1 FROM run_call_receipts a WHERE a.run_id=r.run_id AND a.result_json IS NULL)))
 AND NOT EXISTS(SELECT 1 FROM work_items live WHERE live.status IN ('queued','running')
    AND (live.root_work_id=coalesce(o.root_work_id,o.work_id) OR live.parent_work_id=o.work_id
         OR live.metadata_json->>'delegationRecipientId'=o.work_id OR live.metadata_json->>'previousRunId'=o.work_id))
 AND NOT EXISTS(SELECT 1 FROM browser_runs b JOIN work_items child USING(work_id)
    WHERE b.status IN ('starting','ready','waiting_for_user') AND b.expires_at>?3
    AND (child.work_id=o.work_id OR child.metadata_json->>'delegationRecipientId'=o.work_id))
 AND NOT EXISTS(SELECT 1 FROM deliveries d LEFT JOIN job_runs j ON j.job_run_id=d.source_run_id
    WHERE d.status='pending' AND (d.source_run_id=o.work_id OR j.request_id=o.work_id))
 AND NOT EXISTS(SELECT 1 FROM job_runs WHERE request_id=o.work_id AND status IN ('pending','queued','running'))
 AND NOT EXISTS(SELECT 1 FROM proactivity_opportunities WHERE session_id=o.session_id AND work_id=o.work_id AND status='pending')
 AND NOT EXISTS(SELECT 1 FROM avatar_motion_plans m JOIN avatar_job j USING(candidate_id,avatar_job_id)
    WHERE m.plan_json->>'origin'=o.work_id AND m.plan_json->>'outcome' IS NULL AND j.status IN ('pending','running','partial'))
 AND NOT EXISTS(SELECT 1 FROM idea_schedules i JOIN work_items target ON target.work_id=i.work_id
    WHERE i.research_work_id=o.work_id AND target.status IN ('queued','running'))
 AND NOT EXISTS(SELECT 1 FROM onboarding_handoffs WHERE prepare_work_id=o.work_id AND delivery_work_id IS NULL)`

const prunableRun = settledRun + `
 -- ResumeContext can cross cancelled runs without checkpoints. Keep the last
 -- nonempty run of every resumable task until a successor has its own history.
 AND NOT (o.kind='subagent' AND coalesce(o.metadata_json->>'delegationRole','') IN ('','app_builder')
    AND coalesce(o.metadata_json->>'scheduled',0)=0 AND coalesce(o.metadata_json->>'backgroundSilent',0)=0
    AND NOT EXISTS(SELECT 1 FROM work_records b WHERE b.work_id=o.work_id AND b.domain='app_builder'
       AND (b.payload_json->>'published' IS NOT NULL OR (o.status='completed' AND b.payload_json->>'question' IS NULL)))
    AND NOT EXISTS(SELECT 1 FROM work_items n JOIN run_cursors nc ON nc.run_id=n.work_id
       WHERE n.session_id=o.session_id AND n.kind='subagent' AND n.rowid>o.rowid
       AND n.metadata_json->>'delegationTaskId'=coalesce(o.metadata_json->>'delegationTaskId',o.work_id)
       AND n.status IN ('completed','failed','cancelled') AND nc.item_seq>0 AND nc.item_seq>coalesce(nc.cursor_json->>'PrunedCount',0)))
 -- RecentActions needs the preceding terminal foreground turn, even if a
 -- paused mailbox entry has been overtaken by another foreground request.
 AND NOT EXISTS(SELECT 1 FROM work_items w
    WHERE w.work_id=o.work_id AND ` + foregroundTurn + `
    AND NOT EXISTS(SELECT 1 FROM work_items w
       WHERE w.agent_id=o.agent_id AND w.acceptance_seq>o.acceptance_seq AND w.session_id=o.session_id AND ` + foregroundTurn + `
       AND NOT EXISTS(SELECT 1 FROM work_items cur
          WHERE cur.agent_id=o.agent_id AND cur.acceptance_seq>o.acceptance_seq AND cur.acceptance_seq<w.acceptance_seq
          AND cur.status IN ('queued','running'))))`

func (s *WorkStore) pruneRunBatch(ctx context.Context, id string, cutoff, now time.Time) (int64, error) {
	var removed int64
	err := s.Write(ctx, func(tx *common.Tx) error {
		var seq, final, pruned int64
		err := tx.QueryRowContext(ctx, prunableRun, id, common.TimeBind(cutoff), common.TimeBind(now)).Scan(&seq, &final, &pruned)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		// Delete a contiguous prefix, stepping over the one pinned final item.
		remaining := seq - pruned
		if final > 0 {
			remaining--
		}
		if remaining == 0 {
			return nil
		}
		expected := min(remaining, runItemBatch)
		end := pruned + expected
		if final > 0 && final <= end {
			end++
		}
		res, err := tx.ExecContext(ctx, "DELETE FROM run_items WHERE run_id=? AND item_seq>? AND item_seq<=? AND item_seq<>?", id, pruned, end, final)
		if err != nil {
			return err
		}
		removed = common.Affected(res)
		if removed != expected {
			return errors.New("incomplete run log")
		}
		_, err = tx.ExecContext(ctx, `UPDATE run_cursors SET cursor_json=json_set(cursor_json,'$.PrunedCount',?) WHERE run_id=?`, pruned+removed, id)
		return err
	})
	return removed, err
}
