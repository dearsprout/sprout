package process

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
	processcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/process"
	processdata "github.com/dearsprout/sprout/internal/features/process/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"unicode/utf8"
)

// RegisterProcess reserves an obligation before launching exec. Caller identity,
// call arguments and tool admission are checked against the leased checkpoint;
// model-supplied agent/session IDs cannot choose the completion recipient.
// This is a runtime boundary, not permission to execute on a host.
func (s *ProcessStore) RegisterProcess(ctx context.Context, work workdata.Work, call rttool.Call) (hostport.Owner, error) {
	var owner hostport.Owner
	err := s.Write(ctx, func(tx *common.Tx) error {
		saved, agent, err := transaction.LeasedDelegationWork(ctx, tx, work)
		if err != nil {
			return err
		}
		if saved.SessionID != work.SessionID || !saved.CanExecuteCommand() {
			return recorderr.ErrInvalid
		}
		cp, valid := transaction.AdmittedCall(saved.Resume, call)
		if !valid || call.Name != "process.exec" || call.Step < 0 {
			return recorderr.ErrInvalid
		}
		if err := transaction.CheckProcessResultSequence(ctx, tx, saved, cp.Offsets["2"]); err != nil {
			return err
		}
		var archived bool
		if err := tx.QueryRowContext(ctx, "SELECT archived_at IS NOT NULL FROM active_sessions WHERE session_id=?1", saved.SessionID).Scan(&archived); err != nil {
			return err
		}
		if archived {
			return recorderr.ErrNotFound
		}
		digest := workdata.ToolExecutionDigest(saved.ID, call.ID, call.Step)
		owner = hostport.Owner{SessionID: saved.SessionID, AgentID: agent, ActionID: hex.EncodeToString(digest[:16])}
		var disposition string
		var callHash []byte
		err = tx.QueryRowContext(ctx, "SELECT CASE WHEN stop_reason IS NOT NULL THEN 'revoked' ELSE status END,unhex(call_sha256) FROM process_receipts WHERE action_id=?1", owner.ActionID).Scan(&disposition, &callHash)
		if err == nil && (disposition != "pending" || !bytes.Equal(callHash, processdata.CallDigest(call))) {
			return recorderr.ErrConflict
		}
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO process_receipts(action_id,work_id,session_id,agent_id,call_id,step_seq,process_id,call_sha256)
   VALUES(?1,?2,?3,?4,?5,?6,?7,?8) ON CONFLICT(action_id) DO NOTHING`, owner.ActionID, saved.ID, owner.SessionID, agent, call.ID, call.Step, hostport.ProcessID(owner), common.SHA256Bind(processdata.CallDigest(call)))
		return err
	})
	return owner, err
}

// ReceiveProcessCompletion atomically stores a host result and wakes only its
// originating turn. Returning nil permits the host to Ack its outbox. Terminal
// or archived owners get a durable discarded receipt, never a new conversation.
func (s *ProcessStore) ReceiveProcessCompletion(ctx context.Context, completion hostport.Completion) error {
	return s.settleProcess(ctx, completion, false)
}

// SettleProcessInline records a foreground result already returned to the tool.
// A crash before this commit is recovered through the same private delivery path.
func (s *ProcessStore) SettleProcessInline(ctx context.Context, completion hostport.Completion) error {
	return s.settleProcess(ctx, completion, true)
}

func (s *ProcessStore) settleProcess(ctx context.Context, c hostport.Completion, inline bool) error {
	return s.Write(ctx, func(tx *common.Tx) error { return settleProcessTx(ctx, tx, c, inline) })
}

func settleProcessTx(ctx context.Context, tx *common.Tx, c hostport.Completion, inline bool) error {
	r := c.Result
	if c.Owner.ActionID == "" || c.Owner.SessionID == "" || c.Owner.AgentID == "" || r.SessionID != hostport.ProcessID(c.Owner) || (r.Status != "completed" && r.Status != "failed") || len(r.Stdout)+len(r.Stderr) > 3<<20 || !utf8.ValidString(r.Stdout) || !utf8.ValidString(r.Stderr) {
		return recorderr.ErrInvalid
	}
	// Normalize terminal control bytes only at the model-context boundary;
	// the host retains the original byte logs.
	r = processdata.NormalizeOutput(r)
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(raw)
	var workID, disposition, status, agent, session string
	var previous []byte
	var archived, revoked bool
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(p.work_id,''),p.status,unhex(p.completion_sha256),COALESCE(w.status,'deleted'),COALESCE(w.agent_id,p.agent_id),COALESCE(w.session_id,p.session_id),s.archived_at IS NOT NULL,COALESCE(p.stop_reason='authority_revoked',false)
   FROM process_receipts p LEFT JOIN work_items w USING(work_id) LEFT JOIN active_sessions s ON s.session_id=w.session_id
   WHERE p.action_id=?1 AND p.session_id=?2 AND p.agent_id=?3 AND p.process_id=?4`, c.Owner.ActionID, c.Owner.SessionID, c.Owner.AgentID, r.SessionID).
		Scan(&workID, &disposition, &previous, &status, &agent, &session, &archived, &revoked)
	if err != nil {
		return transaction.Missing(err)
	}
	if agent != c.Owner.AgentID || session != c.Owner.SessionID {
		return recorderr.ErrNotFound
	}
	if disposition != "pending" && len(previous) > 0 {
		if !bytes.Equal(previous, digest[:]) {
			return recorderr.ErrConflict
		}
		return nil
	}
	if workID == "" {
		// Session deletion keeps only routing and the outcome hash, never its
		// output. A late host delivery is safely acknowledged without resurrection.
		_, err = tx.ExecContext(ctx, `UPDATE process_receipts SET status='discarded',completion_json=NULL,completion_sha256=?2,settled_at=COALESCE(settled_at,utc_now()) WHERE action_id=?1`, c.Owner.ActionID, common.SHA256Bind(digest[:]))
		return err
	}
	// Keep the original digest for private host retries. Only the
	// redacted termination notice may enter the runtime inbox.
	if revoked {
		raw, err = json.Marshal(processdata.RevokedResult(r))
		if err != nil {
			return err
		}
	}
	disposition = "delivered"
	if inline {
		disposition = "inline"
	}
	if archived || status != "queued" && status != "running" {
		disposition = "discarded"
	}
	var receiptSequence int64
	if err = tx.QueryRowContext(ctx, `UPDATE sqlite_sequence SET seq=seq+1 WHERE name='process_receipts_received_seq' RETURNING seq`).Scan(&receiptSequence); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE process_receipts SET completion_json=?2,status=?3,settled_at=utc_now(),completion_sha256=?4,
   received_seq=?5 WHERE action_id=?1`, c.Owner.ActionID, string(raw), disposition, common.SHA256Bind(digest[:]), receiptSequence)
	if err != nil {
		return err
	}
	if disposition != "delivered" {
		return nil
	}
	_, err = tx.ExecContext(ctx, `UPDATE work_items SET status='queued',phase='admission',updated_at=utc_now()
   WHERE work_id=?1 AND status='running' AND phase=?2 AND lease_owner_id IS NULL`, workID, transaction.ProcessWaitPhase)
	return err
}

func (s *ProcessStore) ProcessResults(ctx context.Context, work workdata.Work, after int64) ([]processcontract.Result, error) {
	var results []processcontract.Result
	err := s.Write(ctx, func(tx *common.Tx) error {
		agent, err := transaction.AssertLease(ctx, tx, work)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT p.received_seq,p.call_id,p.step_seq,p.completion_json FROM process_receipts p
   JOIN work_items w USING(work_id) JOIN active_sessions s ON s.session_id=w.session_id
   WHERE p.work_id=?1 AND p.session_id=?2 AND p.agent_id=?3 AND s.archived_at IS NULL
   AND p.status='delivered' AND p.received_seq>?4 ORDER BY p.received_seq LIMIT 16`, work.ID, work.SessionID, agent, after)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r processcontract.Result
			var raw json.RawMessage
			if err := rows.Scan(&r.Sequence, &r.CallID, &r.Round, common.JsonInto(&raw)); err != nil {
				return err
			}
			if err := json.Unmarshal(raw, &r.Result); err != nil {
				return err
			}
			results = append(results, r)
		}
		return rows.Err()
	})
	return results, err
}

// ParkProcesses leaves the checkpoint and initiating work intact, releases the
// worker lease, and waits for durable results. Finish must repeat the sequence
// fence in its own transaction to close the read/finish race.
func (s *ProcessStore) ParkProcesses(ctx context.Context, work workdata.Work, cp runagent.Checkpoint) (bool, error) {
	if !cp.Completed || cp.InFlight != nil || len(cp.Pending) > 0 {
		return false, recorderr.ErrInvalid
	}
	var pending bool
	err := s.Write(ctx, func(tx *common.Tx) error {
		_, err := transaction.AssertLease(ctx, tx, work)
		if err != nil {
			return err
		}
		if err := transaction.CheckProcessResultSequence(ctx, tx, work, cp.Offsets["2"]); err != nil {
			return err
		}
		if err := transaction.CheckWorkInputSequence(ctx, tx, work, cp.Offsets["1"]); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM process_receipts WHERE work_id=?1 AND status='pending')`, work.ID).Scan(&pending); err != nil || !pending {
			return err
		}

		if _, err = tx.ExecContext(ctx, `UPDATE work_items SET phase=?2,lease_owner_id=NULL,updated_at=utc_now() WHERE work_id=?1`, work.ID, transaction.ProcessWaitPhase); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=NULL WHERE work_id=?1`, work.ID)
		return err
	})
	return pending && err == nil, err
}

var _ hostport.Receiver = (*ProcessStore)(nil)

// PendingProcesses is a private startup reconciliation API. The coordinator
// invokes it before admitting any new exec call on its exclusively owned host.
func (s *ProcessStore) PendingProcesses(ctx context.Context) ([]hostport.Owner, error) {
	rows, err := s.Pool.QueryContext(ctx, `SELECT session_id,agent_id,action_id FROM process_receipts WHERE status='pending' ORDER BY receipt_seq`)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (hostport.Owner, error) {
		var v hostport.Owner
		err := row.Scan(&v.SessionID, &v.AgentID, &v.ActionID)
		return v, err
	})
}
