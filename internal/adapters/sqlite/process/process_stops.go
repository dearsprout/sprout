package process

import (
	"context"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
	processdata "github.com/dearsprout/sprout/internal/features/process/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// StartProcess serializes the actual, short host launch with cancellation and
// revocation. Never pass a foreground wait or model request as start. Keeping
// process creation in this transaction closes the check-then-start race: either
// the launch precedes cancellation and must be killed, or no process may start.
func (s *ProcessStore) StartProcess(ctx context.Context, work workdata.Work, owner hostport.Owner, call rttool.Call, start func(context.Context) error) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		saved, agent, err := transaction.LeasedDelegationWork(ctx, tx, work)
		if err != nil {
			return err
		}
		if !saved.CanExecuteCommand() || saved.BackgroundCommand() != work.BackgroundCommand() || agent != owner.AgentID || work.SessionID != owner.SessionID {
			return recorderr.ErrNotFound
		}
		cp, valid := transaction.AdmittedCall(saved.Resume, call)
		if !valid || call.Name != "process.exec" {
			return recorderr.ErrConflict
		}
		if err := transaction.CheckWorkInputSequence(ctx, tx, saved, cp.Offsets["1"]); err != nil {
			return err
		}
		if err := transaction.CheckProcessResultSequence(ctx, tx, saved, cp.Offsets["2"]); err != nil {
			return err
		}
		var live string
		if saved.VoiceCallID != "" {
			live, err = transaction.ActiveVoiceCall(ctx, tx, s.VoiceActive, saved.SessionID, saved.ID)
			if err != nil {
				return err
			}
		}
		var admitted bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM process_receipts p JOIN active_sessions s ON s.session_id=p.session_id
   WHERE p.action_id=?1 AND p.work_id=?2 AND p.session_id=?3 AND p.agent_id=?4
   AND EXISTS(SELECT 1 FROM permission_policy pol WHERE pol.singleton AND pol.exec_mode='ask' AND (NOT ?9 OR pol.level IN ('auto','full')) AND (
    NOT ?9 AND EXISTS(SELECT 1 FROM active_approvals a
     WHERE a.work_id=p.work_id AND a.session_id=p.session_id AND a.category='exec' AND a.status='consumed'
     AND a.action_key=p.step_seq||':'||p.call_id AND a.action_sha256=p.call_sha256 AND a.decision='allow_once')
    OR EXISTS(SELECT 1 FROM work_records r
     WHERE r.work_id=p.work_id AND r.domain='exec_review:'||p.step_seq||':'||p.call_id
     AND (r.payload_json->>'reviewId'<>'' OR r.payload_json->>'automatic'=1 OR (NOT ?9 AND r.payload_json->>'levelFull'=1 AND pol.level='full'))
     AND (r.payload_json->>'voiceCallId'='' OR (?8<>'' AND r.payload_json->>'voiceCallId'=?8))
     AND lower(r.payload_json->>'callSha256')=p.call_sha256
     AND r.payload_json->>'policyRevision'=pol.revision)))
   AND p.status='pending' AND p.stop_reason IS NULL AND s.archived_at IS NULL AND p.call_id=?5 AND p.step_seq=?6 AND p.call_sha256=?7)`, owner.ActionID, work.ID, owner.SessionID, agent, call.ID, call.Step, common.SHA256Bind(processdata.CallDigest(call)), live, saved.BackgroundCommand()).Scan(&admitted); err != nil {
			return err
		}
		if !admitted {
			return recorderr.ErrConflict
		}
		return start(ctx)
	})
}

// RevokeProcess records an irrevocable stop for this admitted action. The
// permission page revokes all outstanding actions in its policy transaction.
func (s *ProcessStore) RevokeProcess(ctx context.Context, owner hostport.Owner) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		tag, err := tx.ExecContext(ctx, `UPDATE process_receipts SET stop_reason=COALESCE(stop_reason,'authority_revoked'),
   stop_requested_at=COALESCE(stop_requested_at,utc_now()) WHERE action_id=?1 AND session_id=?2 AND agent_id=?3`, owner.ActionID, owner.SessionID, owner.AgentID)
		if err == nil && common.Affected(tag) == 0 {
			return recorderr.ErrNotFound
		}
		return err
	})
}

func (s *ProcessStore) ProcessStops(ctx context.Context) ([]processdata.Stop, error) {
	rows, err := s.Pool.QueryContext(ctx, `SELECT session_id,agent_id,action_id,completion_sha256 IS NULL FROM process_receipts WHERE stop_reason IS NOT NULL AND stop_confirmed_at IS NULL ORDER BY stop_requested_at,action_id LIMIT 128`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []processdata.Stop
	for rows.Next() {
		var r processdata.Stop
		if err := rows.Scan(&r.Owner.SessionID, &r.Owner.AgentID, &r.Owner.ActionID, &r.AwaitingResult); err != nil {
			return nil, err
		}
		result = append(result, r)
	}
	return result, rows.Err()
}

// ConfirmProcessStop is called only after the host reports a terminal record or
// an absent intent. A timeout or uncertain kill retains the request for retry.
func (s *ProcessStore) ConfirmProcessStop(ctx context.Context, owner hostport.Owner) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		tag, err := tx.ExecContext(ctx, `UPDATE process_receipts SET stop_confirmed_at=COALESCE(stop_confirmed_at,utc_now())
   WHERE action_id=?1 AND session_id=?2 AND agent_id=?3 AND stop_reason IS NOT NULL`, owner.ActionID, owner.SessionID, owner.AgentID)
		if err == nil && common.Affected(tag) == 0 {
			return recorderr.ErrNotFound
		}
		return err
	})
}
