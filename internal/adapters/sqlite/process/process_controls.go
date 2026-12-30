package process

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
	processdata "github.com/dearsprout/sprout/internal/features/process/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func processControlCall(ctx context.Context, tx *common.Tx, work workdata.Work, call rttool.Call, fence bool) (processdata.ControlTicket, error) {
	var t processdata.ControlTicket
	if _, err := processdata.DecodeControl(call); err != nil {
		return t, recorderr.ErrInvalid
	}
	saved, agent, err := transaction.LeasedDelegationWork(ctx, tx, work)
	if err != nil {
		return t, err
	}
	if !saved.CanExecuteCommand() {
		return t, recorderr.ErrInvalid
	}
	cp, valid := transaction.AdmittedCall(saved.Resume, call)
	if !valid {
		return t, recorderr.ErrConflict
	}
	var archived bool
	if err = tx.QueryRowContext(ctx, "SELECT archived_at IS NOT NULL FROM active_sessions WHERE session_id=?1", saved.SessionID).Scan(&archived); err != nil {
		return t, err
	}
	if archived {
		return t, recorderr.ErrNotFound
	}
	if fence {
		var allowed bool
		if err = tx.QueryRowContext(ctx, "SELECT exec_mode='ask' AND (NOT ? OR level<>'ask') FROM permission_policy WHERE singleton", saved.BackgroundCommand()).Scan(&allowed); err != nil {
			return t, err
		}
		if !allowed {
			return t, recorderr.ErrConflict
		}
		if err = transaction.CheckWorkInputSequence(ctx, tx, saved, cp.Offsets["1"]); err != nil {
			return t, err
		}
		if err = transaction.CheckProcessResultSequence(ctx, tx, saved, cp.Offsets["2"]); err != nil {
			return t, err
		}
	}
	if saved.BackgroundCommand() {
		t.WorkID = saved.ID
	}
	digest := workdata.ToolExecutionDigest(work.ID, call.ID, call.Step)
	t.ActionID = hex.EncodeToString(digest[:16])
	t.Owner = hostport.Owner{SessionID: saved.SessionID, AgentID: agent}
	return t, nil
}

func readProcessControl(ctx context.Context, tx *common.Tx, work workdata.Work, call rttool.Call, t *processdata.ControlTicket) (bool, error) {
	var callHash, replyHash []byte
	var processID string
	err := tx.QueryRowContext(ctx, `SELECT process_id,unhex(call_sha256),reply_json,unhex(reply_sha256) FROM process_controls
 WHERE action_id=?1 AND work_id=?2 AND session_id=?3 AND agent_id=?4`, t.ActionID, work.ID, t.Owner.SessionID, t.Owner.AgentID).Scan(&processID, &callHash, &t.Reply, &replyHash)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	req, _ := processdata.DecodeControl(call)
	if !bytes.Equal(callHash, processdata.CallDigest(call)) || processID != req.SessionID {
		return false, recorderr.ErrConflict
	}
	if t.Reply != nil {
		h := sha256.Sum256([]byte(*t.Reply))
		if !bytes.Equal(h[:], replyHash) || tx.Rules.Process.VerifyControlReply(*t.Reply) != nil {
			return false, recorderr.ErrConflict
		}
	}
	return true, nil
}

func processControlTarget(ctx context.Context, tx *common.Tx, call rttool.Call, t *processdata.ControlTicket) error {
	req, _ := processdata.DecodeControl(call)
	if call.Name == "process.list" && t.WorkID != "" {
		rows, err := tx.QueryContext(ctx, `SELECT process_id FROM process_receipts WHERE work_id=? AND session_id=? AND agent_id=? AND stop_reason IS NULL`, t.WorkID, t.Owner.SessionID, t.Owner.AgentID)
		if err != nil {
			return err
		}
		defer rows.Close()
		t.ProcessIDs = make(map[string]bool)
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			t.ProcessIDs[id] = true
		}
		return rows.Err()
	}
	if call.Name == "process.list" {
		return nil
	}
	// The model's session_id is an opaque process id. It never selects a user
	// session or an agent. Even stopped/revoked owners cannot accept new input.
	err := tx.QueryRowContext(ctx, `SELECT action_id FROM process_receipts
 WHERE process_id=?1 AND session_id=?2 AND agent_id=?3 AND work_id IS NOT NULL AND (?4='' OR work_id=?4) AND stop_reason IS NULL`, req.SessionID, t.Owner.SessionID, t.Owner.AgentID, t.WorkID).Scan(&t.Owner.ActionID)
	return transaction.Missing(err)
}

func (s *ProcessStore) PrepareProcessControl(ctx context.Context, work workdata.Work, call rttool.Call) (processdata.ControlTicket, error) {
	var ticket processdata.ControlTicket
	err := s.Write(ctx, func(tx *common.Tx) error {
		var err error
		ticket, err = processControlCall(ctx, tx, work, call, false)
		if err != nil {
			return err
		}
		exists, err := readProcessControl(ctx, tx, work, call, &ticket)
		if err != nil {
			return err
		}
		if ticket.Reply != nil {
			return nil
		}
		checked, err := processControlCall(ctx, tx, work, call, true)
		if err != nil {
			return err
		}
		ticket.Owner = checked.Owner
		if err = processControlTarget(ctx, tx, call, &ticket); err != nil {
			return err
		}
		if exists {
			return nil
		}
		req, _ := processdata.DecodeControl(call)
		_, err = tx.ExecContext(ctx, `INSERT INTO process_controls(action_id,work_id,session_id,agent_id,process_id,call_sha256) VALUES(?1,?2,?3,?4,?5,?6)`, ticket.ActionID, work.ID, ticket.Owner.SessionID, ticket.Owner.AgentID, req.SessionID, common.SHA256Bind(processdata.CallDigest(call)))
		ticket.Fresh = err == nil
		return err
	})
	return ticket, err
}

// DispatchProcessControl keeps a short mutation and receipt write under the
// same cancellation/lease fence. Callers must wait for poll outside this lock.
// A host effect followed by transaction failure leaves a durable pending intent;
// recovery may inspect an existing host receipt but must not repeat an effect.
func (s *ProcessStore) DispatchProcessControl(ctx context.Context, work workdata.Work, call rttool.Call, run func(context.Context, processdata.ControlTicket) (string, error)) (string, error) {
	var reply string
	err := s.Write(ctx, func(tx *common.Tx) error {
		ticket, err := processControlCall(ctx, tx, work, call, false)
		if err != nil {
			return err
		}
		exists, err := readProcessControl(ctx, tx, work, call, &ticket)
		if err != nil {
			return err
		}
		if !exists {
			return recorderr.ErrConflict
		}
		if ticket.Reply != nil {
			reply = *ticket.Reply
			return nil
		}
		checked, err := processControlCall(ctx, tx, work, call, true)
		if err != nil {
			return err
		}
		ticket.Owner = checked.Owner
		if err = processControlTarget(ctx, tx, call, &ticket); err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		reply, err = run(ctx, ticket)
		if err != nil {
			return err
		}
		if err = tx.Rules.Process.VerifyControlReply(reply); err != nil {
			return err
		}
		hash := sha256.Sum256([]byte(reply))
		_, err = tx.ExecContext(ctx, `UPDATE process_controls SET reply_json=?2,reply_sha256=?3,completed_at=utc_now() WHERE action_id=?1`, ticket.ActionID, reply, common.SHA256Bind(hash[:]))
		return err
	})
	if err != nil {
		return "", err
	}
	return reply, nil
}

func (s *ProcessStore) ProcessControlReply(ctx context.Context, work workdata.Work, call rttool.Call) (string, bool, error) {
	var reply string
	var found bool
	err := s.Write(ctx, func(tx *common.Tx) error {
		ticket, err := processControlCall(ctx, tx, work, call, false)
		if err != nil {
			return err
		}
		if _, err = readProcessControl(ctx, tx, work, call, &ticket); err != nil {
			return err
		}
		if ticket.Reply != nil {
			reply, found = *ticket.Reply, true
		}
		return nil
	})
	return reply, found, err
}

var _ processdata.ControlStore = (*ProcessStore)(nil)
