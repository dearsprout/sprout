package voice

import (
	workstore "github.com/dearsprout/sprout/internal/adapters/sqlite/work"

	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	voice "github.com/dearsprout/sprout/internal/features/voice/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"strings"
)

func (s *VoiceStore) SubmitVoiceTask(ctx context.Context, c voice.Session, toolID, sourceItemID, task string) (string, error) {
	if sourceItemID == "" || len(sourceItemID) > 128 || toolID == "" || len(toolID) > 128 || strings.TrimSpace(task) == "" || len(task) > 8000 {
		return "", recorderr.ErrInvalid
	}
	var id string
	err := s.Write(ctx, func(tx *common.Tx) error {
		if err := voiceSessionOpen(ctx, tx, c); err != nil {
			return err
		}
		var ended bool
		if err := tx.QueryRowContext(ctx, `SELECT has_ended FROM active_voice_transcripts WHERE call_id=? AND session_id=?`, c.CallID, c.SessionID).Scan(&ended); err != nil {
			return transaction.Missing(err)
		}
		if ended {
			return recorderr.ErrConflict
		}
		var prior string
		err := tx.QueryRowContext(ctx, `SELECT work_id,task FROM voice_tasks WHERE call_id=? AND tool_call_id=?`, c.CallID, toolID).Scan(&id, &prior)
		if err == nil {
			if prior != task {
				return recorderr.ErrConflict
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		// Bind to an actual recognized user turn, not a tool-invented user message.
		var source string
		if err := tx.QueryRowContext(ctx, `SELECT t.message_id FROM voice_turns t JOIN active_messages m USING(message_id) WHERE t.call_id=? AND t.item_id=? AND m.role='user' ORDER BY m.event_seq DESC LIMIT 1`, c.CallID, "user:"+sourceItemID+":0").Scan(&source); err != nil {
			return transaction.Missing(err)
		}
		id = recorderr.NewID()
		var w workdata.Work
		if err := transaction.Submit(ctx, tx, workdata.Submission{
			ID: id, SessionID: c.SessionID, Kind: workdata.KindChat, Text: task, DeviceBinding: workdata.DeviceBinding{VoiceCallID: c.CallID, InstallationID: c.InstallationID},
		}, &w); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE work_executions SET input_message_id=? WHERE work_id=?`, source, id); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO voice_tasks(call_id,tool_call_id,task,work_id) VALUES(?,?,?,?)`, c.CallID, toolID, task, id)
		return err
	})
	return id, err
}

func (s *VoiceStore) VoiceTaskResult(ctx context.Context, c voice.Session, id string) (voice.TaskResult, error) {
	var belongs bool
	if err := s.Pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM voice_tasks t JOIN active_voice_transcripts c USING(call_id) WHERE t.call_id=? AND c.session_id=? AND t.work_id=?)`, c.CallID, c.SessionID, id).Scan(&belongs); err != nil {
		return voice.TaskResult{}, err
	}
	if !belongs {
		return voice.TaskResult{}, recorderr.ErrNotFound
	}
	work, err := (&workstore.WorkStore{DB: s.DB}).WorkByID(ctx, c.SessionID, id)
	if err != nil {
		return voice.TaskResult{}, err
	}
	result := voice.TaskResult{WorkID: id, Status: work.State, Text: work.Result, Error: work.Error}
	if work.State == "queued" || work.State == "running" || work.State == "completed" {
		result.Pending, err = s.pendingApproval(ctx, c, id)
		if err != nil {
			return voice.TaskResult{}, err
		}
		if result.Pending != nil {
			result.Status = "waiting_approval"
			return result, nil
		}
	}
	if work.State != "completed" {
		return result, nil
	}
	// A delegated root's first answer is only an acknowledgement. Wait for its publication work.
	var children bool
	if err = s.Pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_work_items w WHERE `+transaction.DelegatedChildren+`)`, c.SessionID, id).Scan(&children); err != nil {
		return result, err
	}
	if !children {
		return result, nil
	}
	continuation, err := transaction.ResumeWork(ctx, s.Pool, s.Pool.QueryRowContext(ctx, transaction.WorkSelect+` WHERE w.session_id=? AND w.parent_work_id=? AND w.metadata_json->>'delegationContinuation'=1 AND w.metadata_json->>'avatarOutcome' IS NULL ORDER BY w.created_at DESC LIMIT 1`, c.SessionID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return voice.TaskResult{WorkID: id, Status: "running"}, nil
	}
	if err != nil {
		return result, err
	}
	return voice.TaskResult{WorkID: id, Status: continuation.State, Text: continuation.Result, Error: continuation.Error}, nil
}

// Screen cards from this root or its delegated tasks.
const voiceApprovalSource = `FROM voice_tasks t JOIN active_approvals a ON a.session_id=?1
	JOIN active_work_items w ON w.work_id=a.work_id
	LEFT JOIN active_work_items parent ON w.kind='subagent' AND parent.session_id=?1
		AND parent.work_id=w.metadata_json->>'delegationRecipientId'
	WHERE t.call_id=?2 AND t.work_id=?3
		AND (a.work_id=t.work_id OR parent.work_id=t.work_id OR (parent.kind='subagent' AND parent.metadata_json->>'delegationRecipientId'=t.work_id))`

// Include browser waits after a root acknowledgment and egress reviews
// without a parked execution. An oral question never creates a card.
func (s *VoiceStore) pendingApproval(ctx context.Context, c voice.Session, root string) (*voice.PendingApproval, error) {
	var a voice.PendingApproval
	a.CallID = c.CallID
	err := s.Pool.QueryRowContext(ctx, `SELECT r.payload_json->>'ID',r.work_id,r.payload_json->>'Operation' FROM work_records r
 JOIN work_executions x USING(work_id) JOIN active_work_items w USING(work_id)
 WHERE r.domain='voice_question' AND r.payload_json->>'CallID'=? AND r.payload_json->>'Root'=? AND w.session_id=?
 AND w.status='queued' AND x.approval_id IS NULL AND x.approval_expires_at>utc_now()
 ORDER BY w.updated_at,r.work_id LIMIT 1`, c.CallID, root, c.SessionID).Scan(&a.ID, &a.WorkID, &a.Question)
	if err == nil {
		a.Oral = true
		return &a, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	err = s.Pool.QueryRowContext(ctx, `SELECT a.approval_id,a.work_id,a.revision
 `+voiceApprovalSource+`
 AND a.status='pending' AND a.expires_at>utc_now()
 ORDER BY a.created_at,a.approval_id LIMIT 1`, c.SessionID, c.CallID, root).Scan(&a.ID, &a.WorkID, &a.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// Persist references rather than a second copy of the utterances. The unique
// pending question and user item are consumed together, with no approval grant.
func (s *VoiceStore) RecordVoiceAnswer(ctx context.Context, c voice.Session, a voice.PendingApproval, answer voice.VoiceAnswer) error {
	if !a.Oral || a.ID == "" || a.CallID != c.CallID || answer.ItemID == "" {
		return recorderr.ErrInvalid
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		live, err := transaction.ActiveVoiceCall(ctx, tx, s.VoiceActive, c.SessionID, a.WorkID)
		if err != nil {
			return err
		}
		if live != c.CallID {
			return recorderr.ErrConflict
		}
		res, err := tx.ExecContext(ctx, `UPDATE work_records AS r SET domain='voice_answer:'||?1,
 payload_json=json_set(json_remove(r.payload_json,'$.Operation'),'$.message',m.message_id,'$.response',?2,'$.Interrupted',json(?3),'$.State','pending')
 FROM voice_turns v JOIN active_messages m ON m.message_id=v.message_id JOIN chat_events e ON e.event_seq=m.event_seq
 JOIN active_work_items w ON w.work_id=?4 JOIN work_executions x ON x.work_id=w.work_id
 WHERE r.work_id=w.work_id AND w.status='queued' AND x.approval_id IS NULL AND x.approval_expires_at>utc_now()
 AND r.domain='voice_question' AND r.payload_json->>'ID'=?5 AND r.payload_json->>'CallID'=?6
 AND v.call_id=?6 AND v.item_id='user:'||?1||':0' AND m.role='user' AND e.visibility='visible'
 AND NOT EXISTS(SELECT 1 FROM work_executions orig WHERE orig.work_id=r.payload_json->>'Root' AND orig.input_message_id=m.message_id)
 AND NOT EXISTS(SELECT 1 FROM work_records prev WHERE prev.domain='voice_answer:'||?1 AND prev.payload_json->>'CallID'=?6)`,
			answer.ItemID, answer.ResponseID, fmt.Sprint(answer.Interrupted), a.WorkID, a.ID, c.CallID)
		if err != nil {
			return err
		}
		if common.Affected(res) != 1 {
			return recorderr.ErrConflict
		}
		_, err = tx.ExecContext(ctx, "UPDATE work_executions SET approval_expires_at=NULL WHERE work_id=?", a.WorkID)
		return err
	})
}
