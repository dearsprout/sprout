package process

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"
	processdata "github.com/dearsprout/sprout/internal/features/process/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"unicode/utf8"
)

// CommitProcessReply saves the exact model-facing reply before returning from
// exec. Foreground settlement and this receipt commit together, so a lost tool
// checkpoint cannot cause either re-execution or an extra runtime notification.
func (s *ProcessStore) CommitProcessReply(ctx context.Context, c hostport.Completion) error {
	return s.commitProcessReply(ctx, c)
}

func (s *ProcessStore) CommitProcessModelReply(ctx context.Context, c hostport.Completion) error {
	return s.commitProcessReply(ctx, c)
}

func (s *ProcessStore) commitProcessReply(ctx context.Context, c hostport.Completion) error {
	r := c.Result
	if r.SessionID != hostport.ProcessID(c.Owner) || (r.Status != "running" && r.Status != "completed" && r.Status != "failed") || len(r.Stdout)+len(r.Stderr) > 3<<20 || !utf8.ValidString(r.Stdout) || !utf8.ValidString(r.Stderr) {
		return recorderr.ErrInvalid
	}
	raw, err := json.Marshal(s.Rules.Process.ToolReply(r))
	if err != nil {
		return err
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		var prior *string
		var status, disposition, workID string
		var archived, revoked bool
		err := tx.QueryRowContext(ctx, `SELECT p.work_id,p.tool_reply_json,COALESCE(w.status,'deleted'),p.status,COALESCE(s.archived_at IS NOT NULL,false),COALESCE(p.stop_reason='authority_revoked',false)
 FROM process_receipts p LEFT JOIN work_items w USING(work_id)
 LEFT JOIN active_sessions s ON s.session_id=w.session_id
 WHERE p.action_id=?1 AND p.session_id=?2 AND p.agent_id=?3 AND p.process_id=?4`, c.Owner.ActionID, c.Owner.SessionID, c.Owner.AgentID, r.SessionID).Scan(&workID, &prior, &status, &disposition, &archived, &revoked)
		if err != nil {
			return transaction.Missing(err)
		}
		if revoked && r.Status != "running" {
			r = processdata.RevokedResult(r)
			raw, err = json.Marshal(r)
			if err != nil {
				return err
			}
		}
		if prior != nil {
			if *prior != string(raw) {
				return recorderr.ErrConflict
			}
			if r.Status != "running" {
				// A matching truncated tool reply must not hide a changed full
				// terminal outcome from the existing completion-hash check.
				return settleProcessTx(ctx, tx, c, true)
			}
			return nil
		}
		// Every new receipt has a model projection bound to the admitted work.
		var modelReply *string
		var modelVersion *int
		{
			promptCtx, err := processReplyPromptContext(ctx, tx, workID)
			if err != nil {
				return err
			}
			wire, err := s.Rules.Process.ModelExecReply(promptCtx, r)
			if err != nil {
				return err
			}
			version := processdata.ModelReplyVersion
			modelReply, modelVersion = &wire, &version
		}
		terminal := r.Status != "running"
		if terminal {
			if err := settleProcessTx(ctx, tx, c, true); err != nil {
				return err
			}
		}
		if archived || status != "running" && status != "queued" {
			if terminal {
				return nil
			}
			return recorderr.ErrConflict
		}
		// Once a completion has been delivered, recovery must consume that event;
		// it must not invent a second full terminal tool reply.
		if disposition != "pending" && disposition != "inline" {
			return recorderr.ErrConflict
		}
		_, err = tx.ExecContext(ctx, `UPDATE process_receipts SET tool_reply_json=?2,model_reply_json=?3,model_reply_version=?4 WHERE action_id=?1`, c.Owner.ActionID, string(raw), modelReply, modelVersion)
		return err
	})
}

// ProcessToolReply is read-only recovery, never an execution authorization. A
// missing receipt stays unknown; the caller must not synthesize or replay exec.
func (s *ProcessStore) ProcessToolReply(ctx context.Context, work workdata.Work, call rttool.Call) (string, bool, error) {
	return s.processReply(ctx, work, call, false)
}

func (s *ProcessStore) ProcessModelReply(ctx context.Context, work workdata.Work, call rttool.Call) (string, bool, error) {
	return s.processReply(ctx, work, call, true)
}

func (s *ProcessStore) processReply(ctx context.Context, work workdata.Work, call rttool.Call, model bool) (string, bool, error) {
	var reply string
	found := false
	err := s.Write(ctx, func(tx *common.Tx) error {
		saved, agent, err := transaction.LeasedDelegationWork(ctx, tx, work)
		if err != nil {
			return err
		}
		_, valid := transaction.AdmittedCall(saved.Resume, call)
		if !valid || call.Name != "process.exec" {
			return recorderr.ErrConflict
		}
		if !saved.CanExecuteCommand() {
			return recorderr.ErrInvalid
		}
		digest := workdata.ToolExecutionDigest(saved.ID, call.ID, call.Step)
		var raw *string
		var callHash []byte
		var modelRaw *string
		var modelVersion *int
		err = tx.QueryRowContext(ctx, `SELECT p.tool_reply_json,unhex(p.call_sha256),p.model_reply_json,p.model_reply_version FROM process_receipts p
 JOIN active_sessions s ON s.session_id=p.session_id
 WHERE p.action_id=?1 AND p.work_id=?2 AND p.session_id=?3 AND p.agent_id=?4 AND s.archived_at IS NULL`, hex.EncodeToString(digest[:16]), saved.ID, saved.SessionID, agent).Scan(&raw, &callHash, &modelRaw, &modelVersion)
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		if raw == nil || !bytes.Equal(callHash, processdata.CallDigest(call)) {
			return nil
		}
		var decoded execcontract.Result
		if json.Unmarshal([]byte(*raw), &decoded) != nil || decoded.SessionID != hostport.ProcessID(hostport.Owner{SessionID: saved.SessionID, AgentID: agent, ActionID: hex.EncodeToString(digest[:16])}) || decoded.Status != "running" && decoded.Status != "completed" && decoded.Status != "failed" {
			return recorderr.ErrConflict
		}
		canonical, err := json.Marshal(s.Rules.Process.ToolReply(decoded))
		if err != nil || string(canonical) != *raw {
			return recorderr.ErrConflict
		}
		if modelRaw != nil || modelVersion != nil {
			if modelRaw == nil || modelVersion == nil || *modelVersion != processdata.ModelReplyVersion {
				return recorderr.ErrConflict
			}
			promptCtx, err := processReplyPromptContext(ctx, tx, saved.ID)
			if err != nil {
				return err
			}
			expected, err := s.Rules.Process.ModelExecReply(promptCtx, decoded)
			if err != nil || expected != *modelRaw {
				return recorderr.ErrConflict
			}
		}
		reply, found = *raw, true
		if model {
			if modelRaw == nil {
				return recorderr.ErrConflict
			}
			reply = *modelRaw
		}
		return nil
	})
	return reply, found, err
}

// Recovery uses the work's durable prompt revision, never the caller's latest
// configuration. An unbound work cannot establish a model-facing receipt.
func processReplyPromptContext(ctx context.Context, tx *common.Tx, workID string) (context.Context, error) {
	raw, err := common.BoundSnapshot(ctx, tx, workID, nil)
	if err == sql.ErrNoRows {
		return nil, recorderr.ErrConflict
	}
	if err != nil {
		return nil, err
	}
	return tx.Rules.Prompts.Restore(ctx, raw)
}
