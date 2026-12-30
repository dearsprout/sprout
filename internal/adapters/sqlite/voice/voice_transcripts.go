package voice

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	voice "github.com/dearsprout/sprout/internal/features/voice/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"strings"
	"time"
	"unicode/utf8"
)

const MaxVoiceTextBytes = 128 << 10

func voiceSessionOpen(ctx context.Context, tx *common.Tx, c voice.Session) error {
	var open bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_sessions WHERE session_id=? AND archived_at IS NULL)`, c.SessionID).Scan(&open); err != nil {
		return err
	}
	if !open {
		return recorderr.ErrNotFound
	}
	return nil
}

func (s *VoiceStore) BeginVoiceTranscript(ctx context.Context, c voice.Session, snapshot voice.Context) error {
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		if s.Restarting.Load() {
			return recorderr.ErrConflict
		}
		if err := voiceSessionOpen(ctx, tx, c); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO voice_transcripts(call_id,session_id,context_json) VALUES(?,?,?)`, c.CallID, c.SessionID, string(raw))
		return err
	})
}

// ApplyVoiceTranscript is a projection only: it never submits a model work item.
func (s *VoiceStore) ApplyVoiceTranscript(ctx context.Context, c voice.Session, e voice.Event) error {
	if len(e.Text) > MaxVoiceTextBytes || !utf8.ValidString(e.Text) || len(e.ID) > 160 {
		return recorderr.ErrInvalid
	}
	return s.Write(ctx, func(tx *common.Tx) error {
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
		if e.ID != "" {
			res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO voice_received_events(call_id,event_id) VALUES(?,?)`, c.CallID, e.ID)
			if err != nil {
				return err
			}
			n, _ := res.RowsAffected()
			if n == 0 {
				return nil
			}
		}
		switch e.Type {
		case "opening.text":
			if c.Opening == nil || e.ID != "host:opening" {
				return recorderr.ErrInvalid
			}
			return transaction.AppendNotifiableAssistantMessage(ctx, tx, c.SessionID, "", c.Opening.Content, nil, "", time.Now())
		case "user.echo":
			if e.ItemID == "" {
				return recorderr.ErrInvalid
			}
			// Unlike failed ASR, a confirmed echo must not release the
			// pending assistant text on timeout, hangup or crash recovery.
			_, err := tx.ExecContext(ctx, `DELETE FROM voice_pending_events WHERE call_id=? AND user_item_id=?`, c.CallID, e.ItemID)
			return err
		case "user.final", "user.failed", "user.timeout":
			if e.ItemID == "" {
				return fmt.Errorf("%w: missing voice input", recorderr.ErrInvalid)
			}
			hasText := e.Type == "user.final" && strings.TrimSpace(e.Text) != ""
			if hasText {
				if err := projectVoiceEvent(ctx, tx, c, e); err != nil {
					return err
				}
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO voice_inputs(call_id,user_item_id,has_text) VALUES(?,?,?)
				ON CONFLICT(call_id,user_item_id) DO UPDATE SET has_text=1,reserved_seq=NULL WHERE excluded.has_text=1`, c.CallID, e.ItemID, hasText)
			if err != nil {
				return err
			}
			return flushVoicePending(ctx, tx, c, e.ItemID)
		case "assistant.delta", "assistant.final":
			if e.ItemID == "" && e.ResponseID == "" {
				return recorderr.ErrInvalid
			}
			if e.UserItemID != "" {
				var resolved bool
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM voice_inputs WHERE call_id=? AND user_item_id=?)`, c.CallID, e.UserItemID).Scan(&resolved); err != nil {
					return err
				}
				if !resolved {
					return queueVoiceEvent(ctx, tx, c, e)
				}
			}
		case "interrupt", "response.completed":
			// Client cancels and provider terminals must follow their own buffered deltas.
			err := tx.QueryRowContext(ctx, `SELECT user_item_id FROM voice_pending_events WHERE call_id=? AND response_id=? LIMIT 1`, c.CallID, e.ResponseID).Scan(&e.UserItemID)
			if err == nil {
				return queueVoiceEvent(ctx, tx, c, e)
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		default:
			return nil
		}
		return projectVoiceEvent(ctx, tx, c, e)
	})
}

// Pending events already passed deduplication. Replay only the projection, in
// the same write transaction as the user message and removal of the queue.
func projectVoiceEvent(ctx context.Context, tx *common.Tx, c voice.Session, e voice.Event) error {
	switch e.Type {
	case "interrupt":
		return finishVoiceTurns(ctx, tx, c, e.ResponseID, "interrupted", true)
	case "response.completed":
		return finishVoiceTurns(ctx, tx, c, e.ResponseID, "completed", false)
	}
	role, status := "assistant", "streaming"
	if e.Type == "user.final" {
		role, status = "user", "completed"
	}
	if e.Type == "assistant.final" {
		status = "completed"
	}
	key := e.ItemID
	if key == "" {
		key = e.ResponseID
	}
	if key == "" {
		return fmt.Errorf("%w: missing transcript item", recorderr.ErrInvalid)
	}
	key = fmt.Sprintf("%s:%s:%d", role, key, e.ContentIndex)
	var id, body string
	var raw []byte
	var deleted bool
	err := tx.QueryRowContext(ctx, `SELECT t.message_id,coalesce(m.body,''),t.metadata_json,m.deleted_at IS NOT NULL FROM voice_turns t JOIN message_history m USING(message_id) WHERE t.call_id=? AND t.item_id=?`, c.CallID, key).Scan(&id, &body, &raw, &deleted)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if deleted {
		return nil
	}
	meta := chatdata.VoiceMessage{CallID: c.CallID, Status: status, Revision: 1}
	if err == nil {
		if err = json.Unmarshal(raw, &meta); err != nil {
			return err
		}
		if meta.Status == "interrupted" || meta.Status == "completed" && (role == "user" || e.Type == "assistant.delta") {
			return nil
		}
		text := e.Text
		if e.Type == "assistant.delta" {
			text = body + text
		}
		if text == "" {
			text = body
		}
		if len(text) > MaxVoiceTextBytes {
			return recorderr.ErrInvalid
		}
		if text == body && status == meta.Status {
			return nil
		}
		meta.Status = status
		meta.Revision++
		return updateVoiceMessage(ctx, tx, c, id, text, meta)
	}
	if strings.TrimSpace(e.Text) == "" {
		return nil
	}
	id = recorderr.NewID()
	seq, err := voiceMessageSeq(ctx, tx, c, e)
	if err != nil {
		return err
	}
	if err = transaction.AppendEventWithSeq(ctx, tx, c.SessionID, "", "message.created", e.Text, role, nil, id, time.Now(), seq); err != nil {
		return err
	}
	raw, _ = json.Marshal(meta)
	if _, err = tx.ExecContext(ctx, `INSERT INTO voice_turns(call_id,item_id,response_id,message_id,metadata_json) VALUES(?,?,?,?,?)`, c.CallID, key, e.ResponseID, id, string(raw)); err != nil {
		return err
	}
	// A late transcript fills a gap before the live cursor. Publish its
	// creation once at the tail, keeping its original history position.
	if role == "user" && seq != 0 {
		return transaction.AppendEventAt(ctx, tx, c.SessionID, "", "message.created", "", "", nil, id, time.Now())
	}
	return nil
}

func updateVoiceMessage(ctx context.Context, tx *common.Tx, c voice.Session, id, text string, meta chatdata.VoiceMessage) error {
	raw, _ := json.Marshal(meta)
	if _, err := tx.ExecContext(ctx, `UPDATE messages SET body=? WHERE message_id=?`, text, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE chat_events SET payload_json=json_set(payload_json,'$.data.text',?) WHERE event_seq=(SELECT event_seq FROM active_messages WHERE message_id=?)`, text, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE voice_turns SET metadata_json=? WHERE message_id=?`, string(raw), id); err != nil {
		return err
	}
	return transaction.MessageUpdated(ctx, tx, c.SessionID, "", id, nil)
}

func finishVoiceTurns(ctx context.Context, tx *common.Tx, c voice.Session, response, status string, includeCompleted bool) error {
	rows, err := tx.QueryContext(ctx, `SELECT t.message_id,m.body,t.metadata_json FROM voice_turns t JOIN active_messages m USING(message_id) WHERE t.call_id=? AND m.role='assistant' AND (?='' OR t.response_id=?)`, c.CallID, response, response)
	if err != nil {
		return err
	}
	type turn struct {
		id, text string
		meta     chatdata.VoiceMessage
	}
	var turns []turn
	for rows.Next() {
		var t turn
		var raw []byte
		if err = rows.Scan(&t.id, &t.text, &raw); err != nil {
			break
		}
		if err = json.Unmarshal(raw, &t.meta); err != nil {
			break
		}
		if t.meta.Status == "streaming" || includeCompleted && response != "" && t.meta.Status == "completed" {
			turns = append(turns, t)
		}
	}
	rowerr := rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if rowerr != nil {
		return rowerr
	}
	for _, t := range turns {
		t.meta.Status = status
		t.meta.Revision++
		if err := updateVoiceMessage(ctx, tx, c, t.id, t.text, t.meta); err != nil {
			return err
		}
	}
	return nil
}

func (s *VoiceStore) EndVoiceTranscript(ctx context.Context, c voice.Session) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		var session string
		if err := tx.QueryRowContext(ctx, `SELECT session_id FROM active_voice_transcripts WHERE call_id=?`, c.CallID).Scan(&session); err != nil {
			return transaction.Missing(err)
		}
		if session != c.SessionID {
			return recorderr.ErrNotFound
		}
		if err := flushVoicePending(ctx, tx, c, ""); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM voice_inputs WHERE call_id=?`, c.CallID); err != nil {
			return err
		}
		if err := finishVoiceTurns(ctx, tx, c, "", "interrupted", false); err != nil {
			return err
		}
		// Release oral waits to the normal chat policy, including on recovery.
		if _, err := tx.ExecContext(ctx, `UPDATE work_executions SET approval_expires_at=NULL WHERE approval_id IS NULL AND work_id IN (
 SELECT work_id FROM work_records WHERE domain='voice_question' AND payload_json->>'CallID'=?)`, c.CallID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM work_records WHERE domain='voice_question' AND payload_json->>'CallID'=?`, c.CallID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE voice_transcripts SET has_ended=1 WHERE call_id=?`, c.CallID)
		return err
	})
}

// RecoverVoiceTranscripts settles streams lost with the previous process.
func (s *VoiceStore) RecoverVoiceTranscripts(ctx context.Context) error {
	rows, err := s.Pool.QueryContext(ctx, `SELECT session_id,call_id FROM active_voice_transcripts WHERE has_ended=0`)
	if err != nil {
		return err
	}
	var calls []voice.Session
	for rows.Next() {
		var c voice.Session
		if err = rows.Scan(&c.SessionID, &c.CallID); err != nil {
			break
		}
		calls = append(calls, c)
	}
	rowerr := rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if rowerr != nil {
		return rowerr
	}
	for _, c := range calls {
		if err = s.EndVoiceTranscript(ctx, c); err != nil {
			return err
		}
	}
	return nil
}
