package ideas

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

// TransferOpportunities transfers the single selector to an already admitted
// daily pass. Both jobs keep the same frozen input and prompt revision. The
// source record is immutable after this transaction releases its lease.
func (s *IdeasStore) TransferOpportunities(ctx context.Context, w workdata.Work) (bool, error) {
	if w.Kind != data.WorkKind {
		return false, record.ErrInvalid
	}
	var moved bool
	err := s.Write(ctx, func(tx *common.Tx) error {
		agent, err := transaction.AssertLease(ctx, tx, w)
		if err != nil {
			return err
		}
		var reserved bool
		err = tx.QueryRowContext(ctx, `SELECT i.mode='proactivity' AND i.admitted_date<>'' AND i.admitted_date>(SELECT max(last_success_date) FROM idea_schedules)
 FROM idea_schedules i JOIN proactivity_checks c USING(session_id,work_id) WHERE i.session_id=?1 AND i.work_id=?2`, w.SessionID, w.ID).Scan(&reserved)
		if err != nil || !reserved {
			return err
		}
		var next workdata.Work
		if err := transaction.Submit(ctx, tx, workdata.Submission{ID: record.NewID(), Kind: ideasdata.WorkKind, SessionID: w.SessionID, Model: w.Model, Text: w.Text}, &next); err != nil {
			return err
		}
		// The handoff changes ownership, not the retry allowance of this observation.
		if _, err = tx.ExecContext(ctx, `UPDATE work_executions SET failed_attempt_count=(SELECT failed_attempt_count FROM work_executions WHERE work_id=?2) WHERE work_id=?1`, next.ID, w.ID); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE work_items SET snapshot_id=src.snapshot_id FROM active_work_items src
 WHERE work_items.work_id=?1 AND src.work_id=?2 AND src.snapshot_id IS NOT NULL`, next.ID, w.ID); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE idea_schedules SET work_id=?1,research_work_id=?2,is_pending=1,mode='paired' WHERE work_id=?2`, next.ID, w.ID); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE proactivity_checks SET work_id=?1 WHERE work_id=?2`, next.ID, w.ID); err != nil {
			return err
		}
		moved = true
		return transaction.Terminalize(ctx, tx, w.ID, agent, "completed", "opportunities_ready", "")
	})
	return moved, err
}

// Only the owning session's completed research can seed another job. The
// consumer validates the checkpoint and all permissions again before use.
func (s *IdeasStore) IdeaResearch(ctx context.Context, w workdata.Work) (json.RawMessage, bool, error) {
	var raw []byte
	var paired bool
	err := s.Pool.QueryRowContext(ctx, `SELECT r.payload_json,i.mode='paired' FROM idea_schedules i
 JOIN active_work_items target ON target.work_id=i.work_id AND target.session_id=i.session_id AND target.kind='ideas'
 LEFT JOIN active_work_items source ON source.work_id=i.research_work_id AND source.session_id=i.session_id AND source.status='completed' AND source.kind='proactivity'
 LEFT JOIN work_records r ON r.work_id=source.work_id AND r.domain='observation'
  JOIN work_executions e ON e.work_id=target.work_id
 WHERE i.session_id=?1 AND i.work_id=?2 AND target.status='running' AND target.lease_owner_id=?3 AND e.generation=?4 AND e.lease_expires_at>utc_now()`, w.SessionID, w.ID, w.Owner, w.Generation).Scan(&raw, &paired)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, record.ErrConflict
	}
	if err == nil && paired && len(raw) == 0 {
		return nil, false, record.ErrConflict
	}
	return raw, paired, err
}
