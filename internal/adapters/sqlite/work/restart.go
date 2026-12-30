package work

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

const busySQL = `EXISTS(SELECT 1 FROM active_work_items WHERE work_id<>?1 AND status='running')
 OR EXISTS(SELECT 1 FROM active_voice_transcripts WHERE NOT has_ended)
 OR EXISTS(SELECT 1 FROM active_browser_runs WHERE status IN ('starting','ready','waiting_for_user'))`

// ReserveIdle closes the same gate for updates requested outside a chat.
func (s *WorkStore) ReserveIdle(ctx context.Context, reserve bool) (bool, error) {
	var busy, armed bool
	err := s.Write(ctx, func(tx *common.Tx) error {
		if s.Restarting.Load() {
			return record.ErrConflict
		}
		if err := tx.QueryRowContext(ctx, "SELECT "+busySQL, "").Scan(&busy); err != nil {
			return err
		}
		if !busy && reserve {
			s.Restarting.Store(true)
			armed = true
		}
		return nil
	})
	if err != nil && armed {
		s.Restarting.Store(false)
	}
	return !busy && err == nil, err
}

// Reserve the restart and close the claim gate in the same writer critical
// section. The gate is process local. Only the recovery receipt survives.
func (s *WorkStore) ArmRestart(ctx context.Context, w workdata.Work, boot, effect, approval, action, operation string) (bool, error) {
	armed := false
	err := s.Write(ctx, func(tx *common.Tx) error {
		if !w.MainText() || s.Restarting.Load() {
			return record.ErrConflict
		}
		if _, err := transaction.AssertLease(ctx, tx, w); err != nil {
			return err
		}
		var inputSeq int64
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(checkpoint_json->>'workInputSeq',0) FROM work_executions WHERE work_id=?`, w.ID).Scan(&inputSeq); err != nil {
			return err
		}
		if err := transaction.CheckWorkInputSequence(ctx, tx, w, inputSeq); err != nil {
			return err
		}
		var busy, valid bool
		if err := tx.QueryRowContext(ctx, `SELECT `+busySQL+`,
 EXISTS(SELECT 1 FROM active_approvals WHERE approval_id=?2 AND work_id=?1 AND action_name=?3 AND action_name IN ('sprout.restart','sprout.apply_update') AND category='instance' AND status='consumed' AND decision='allow_once')
 AND NOT EXISTS(SELECT 1 FROM work_records WHERE work_id=?1 AND domain='instance_restart')`, w.ID, approval, action).Scan(&busy, &valid); err != nil {
			return err
		}
		if !valid {
			return record.ErrConflict
		}
		if busy {
			return nil
		}
		if err := transaction.StoreDomain(ctx, tx, w.ID, "instance_restart", map[string]string{"boot": boot, "effect": effect, "approval": approval, "operation": operation}); err != nil {
			return err
		}
		s.Restarting.Store(true)
		armed = true
		return nil
	})
	if err != nil && armed {
		s.Restarting.Store(false)
	}
	return armed && err == nil, err
}
func (s *WorkStore) CancelRestart(ctx context.Context, id, boot string) error {
	defer s.Restarting.Store(false)
	return s.Write(ctx, func(tx *common.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE work_records SET payload_json=json_set(payload_json,'$.failed',1) WHERE work_id=? AND domain='instance_restart' AND payload_json->>'boot'=?`, id, boot)
		return err
	})
}
func (s *WorkStore) Restarted(ctx context.Context, id, boot, effect string) (bool, string, error) {
	var done bool
	var op string
	err := s.Pool.QueryRowContext(ctx, `SELECT payload_json->>'boot'<>?2 AND payload_json->>'effect'=?3 AND payload_json->>'failed' IS NULL,coalesce(payload_json->>'operation','') FROM work_records WHERE work_id=?1 AND domain='instance_restart'`, id, boot, effect).Scan(&done, &op)
	if errors.Is(err, sql.ErrNoRows) {
		return false, "", nil
	}
	return done, op, err
}

func (s *WorkStore) RecordUpdateResult(ctx context.Context, id string, result any) error {
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE work_records SET payload_json=json_set(payload_json,'$.result',json(?2)) WHERE domain='instance_restart' AND payload_json->>'operation'=?1 AND payload_json->>'result' IS NULL`, id, string(raw))
		return err
	})
}
func (s *WorkStore) UpdateResult(ctx context.Context, id string) (string, error) {
	var raw string
	err := s.Pool.QueryRowContext(ctx, `SELECT coalesce(payload_json->>'result','') FROM work_records WHERE work_id=? AND domain='instance_restart'`, id).Scan(&raw)
	return raw, err
}
