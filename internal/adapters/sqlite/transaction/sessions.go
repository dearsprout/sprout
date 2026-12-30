package transaction

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"strings"
	"time"
)

const SessionSelect = `SELECT s.session_id, p.title, s.updated_at, p.kind,
	COALESCE(p.parent_session_id,''), COALESCE(m.message_id,''),
	s.created_at, s.archived_at IS NOT NULL, p.pinned_at IS NOT NULL, p.is_primary, preview.message_id,
	CASE WHEN preview.body='' AND refs.cards_json->>'$[0].kind'='browser_run' THEN refs.cards_json->>'$[0].title'
		ELSE substr(preview.body,1,2001) END, preview.role, preview.created_at
	FROM active_sessions s JOIN active_session_settings p USING(session_id)
	LEFT JOIN active_messages m ON m.event_seq=p.parent_event_seq
 LEFT JOIN active_messages preview ON preview.event_seq=(
  SELECT pm.event_seq FROM session_events pse
  JOIN active_messages pm USING(event_seq) JOIN chat_events pe USING(event_seq)
  WHERE (pse.session_id=s.session_id OR (pse.session_id=p.parent_session_id AND pse.event_seq<=p.parent_event_seq))
   AND pe.visibility='visible' AND pm.role IN ('user','assistant')
  ORDER BY pm.event_seq DESC LIMIT 1
 )
 LEFT JOIN active_message_parts refs ON refs.event_seq=preview.event_seq AND refs.session_id=s.session_id`

const SessionByID = SessionSelect + ` WHERE s.session_id=?1`

func RequireOpenSession(ctx context.Context, tx *common.Tx, id string) error {
	var open bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM active_sessions
		WHERE session_id=?1 AND archived_at IS NULL)`, id).Scan(&open); err != nil {
		return err
	}
	if !open {
		return recorderr.ErrNotFound
	}
	return nil
}

func ScanSession(row common.Scanner) (chatdata.Session, error) {
	var session chatdata.Session
	var previewID, body, role sql.NullString
	var at *time.Time
	err := row.Scan(&session.ID, &session.Title, common.TimeInto(&session.UpdatedAt), &session.Kind, &session.SourceSessionID, &session.SourceMessageID, common.TimeInto(&session.CreatedAt), &session.Archived, &session.Pinned, &session.IsPrimary, &previewID, &body, &role, common.NullableTimeInto(&at))
	if previewID.Valid && at != nil {
		text := []rune(strings.Join(strings.Fields(body.String), " "))
		if len(text) > 200 {
			text = append(text[:200], '…')
		}
		session.LastMessage = &chatdata.SessionLastMessage{Text: string(text), FromUser: role.String == "user", CreatedAt: at.UTC()}
	}
	if session.Kind == chatdata.SessionSideChat {
		session.Mode = chatdata.SessionFresh
		if session.SourceSessionID != "" {
			session.Mode = chatdata.SessionFork
		}
	}
	return session, err
}

func CreateSession(ctx context.Context, tx *common.Tx, input chatdata.SessionInput) (chatdata.Session, bool, error) {
	if strings.HasPrefix(input.ID, "mailbox:") {
		return chatdata.Session{}, false, recorderr.ErrInvalid
	}
	existing, err := ScanSession(tx.QueryRowContext(ctx, SessionByID, input.ID))
	if err == nil {
		if existing.Kind != input.Kind || existing.SourceSessionID != input.SourceSessionID ||
			(input.SourceMessageID != "" && existing.SourceMessageID != input.SourceMessageID) {
			return chatdata.Session{}, false, recorderr.ErrConflict
		}
		return existing, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return chatdata.Session{}, false, err
	}
	deleted, err := SessionIsDeleted(ctx, tx, input.ID)
	if err != nil {
		return chatdata.Session{}, false, err
	}
	if deleted {
		return chatdata.Session{}, false, recorderr.ErrConflict
	}
	if input.Kind == chatdata.SessionChat {
		var hasPrimary bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_session_settings WHERE is_primary)`).Scan(&hasPrimary); err != nil {
			return chatdata.Session{}, false, err
		}
		if hasPrimary {
			return chatdata.Session{}, false, recorderr.ErrConflict
		}
	}

	var boundary *int64
	if input.Mode == chatdata.SessionFork {
		var kind chatdata.SessionKind
		err := tx.QueryRowContext(ctx, `SELECT p.kind,(SELECT m.event_seq FROM active_session_events se JOIN active_messages m USING(event_seq) WHERE se.session_id=s.session_id AND (?2='' OR m.message_id=?2) ORDER BY m.event_seq DESC LIMIT 1)
 FROM active_sessions s JOIN active_session_settings p USING(session_id) WHERE s.session_id=?1 AND s.archived_at IS NULL`, input.SourceSessionID, input.SourceMessageID).Scan(&kind, &boundary)
		if err != nil {
			return chatdata.Session{}, false, Missing(err)
		}
		if kind == chatdata.SessionSideChat {
			return chatdata.Session{}, false, fmt.Errorf("%w: the source must be a chat or app", recorderr.ErrInvalid)
		}
		if input.SourceMessageID != "" && boundary == nil {
			return chatdata.Session{}, false, recorderr.ErrNotFound
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO sessions(session_id) VALUES(?1) ON CONFLICT DO NOTHING", input.ID); err != nil {
		return chatdata.Session{}, false, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO session_settings(session_id,title,kind,parent_session_id,parent_event_seq)
		VALUES(?1,?2,?3,NULLIF(?4,''),?5)`, input.ID, input.Title, input.Kind, input.SourceSessionID, boundary); err != nil {
		return chatdata.Session{}, false, err
	}
	session, err := ScanSession(tx.QueryRowContext(ctx, SessionByID, input.ID))
	return session, true, err
}

// A fork reads the source prefix captured at creation. Its stream and writes
// still use only the events owned by the fork itself.
const SessionTranscript = `session_transcript AS NOT MATERIALIZED (
	SELECT se.event_seq, false AS inherited FROM active_session_events se WHERE se.session_id=?1
	UNION ALL
	SELECT se.event_seq, true AS inherited
	FROM active_session_settings p
	JOIN session_events se ON se.session_id=p.parent_session_id AND se.event_seq<=p.parent_event_seq
	WHERE p.session_id=?1
)`

type EventPayload struct {
	WorkID string `json:"workId,omitempty"`
	// Internal metadata preserves reaction history across retries. Neither
	// this nor the deferred transcript marker is part of the public envelope.
	Reaction *chatdata.MessageReaction `json:"reaction,omitempty"`
	Deferred bool                      `json:"deferred,omitempty"`
	Data     json.RawMessage           `json:"data,omitempty"`
}

// MessageUpdated points at the original message. Only the changed emoji
// is needed separately for the model's turn-bounded reaction context.
func MessageUpdated(ctx context.Context, tx *common.Tx, sessionID, workID, messageID string, reaction *chatdata.MessageReaction) error {
	return saveEvent(ctx, tx, sessionID, "message.updated", "", "", messageID, time.Now(), 0, EventPayload{WorkID: workID, Reaction: reaction})
}

func AppendEvent(ctx context.Context, tx *common.Tx, sessionID, workID, kind, text, role string, data json.RawMessage) error {
	return AppendEventAt(ctx, tx, sessionID, workID, kind, text, role, data, "", time.Now())
}

func AppendEventAt(ctx context.Context, tx *common.Tx, sessionID, workID, kind, text, role string, data json.RawMessage, messageID string, at time.Time) error {
	return AppendEventWithSeq(ctx, tx, sessionID, workID, kind, text, role, data, messageID, at, 0)
}

// Zero uses the ordinary SQLite allocator. Voice can reserve a gap for late ASR.
func AppendEventWithSeq(ctx context.Context, tx *common.Tx, sessionID, workID, kind, text, role string, data json.RawMessage, messageID string, at time.Time, reserved int64) error {
	return appendProjectedEvent(ctx, tx, sessionID, workID, kind, text, text, role, data, messageID, at, reserved)
}

// Keep wire text separate from the searchable body. An UPDATE after
// insertion would invalidate the current external runtime thread.
func appendProjectedEvent(ctx context.Context, tx *common.Tx, sessionID, workID, kind, text, body, role string, data json.RawMessage, messageID string, at time.Time, reserved int64) error {
	event := EventPayload{WorkID: workID, Data: data}
	if role != "" {
		if messageID == "" {
			messageID = recorderr.NewID()
		}
		event.Deferred = reserved != 0 && role == "user"
		fields := map[string]json.RawMessage{}
		if len(data) > 0 {
			if err := json.Unmarshal(data, &fields); err != nil {
				return err
			}
			if fields == nil {
				return recorderr.ErrInvalid
			}
		}
		fields["text"], _ = json.Marshal(text)
		fields["id"], _ = json.Marshal(messageID)
		fields["role"], _ = json.Marshal(role)
		var err error
		if event.Data, err = json.Marshal(fields); err != nil {
			return err
		}
	} else if kind == "work.failed" {
		event.Data, _ = json.Marshal(map[string]string{"error": text})
	}
	return saveEvent(ctx, tx, sessionID, kind, body, role, messageID, at, reserved, event)
}

func saveEvent(ctx context.Context, tx *common.Tx, sessionID, kind, body, role, messageID string, at time.Time, reserved int64, event EventPayload) error {
	workID := event.WorkID
	eventKind := "work"
	if role != "" {
		eventKind = "message"
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	var seq int64
	err = tx.QueryRowContext(ctx, `INSERT INTO chat_events(kind,event_name,transcript_surface,visibility,source,message_id,role,payload_json,created_at,event_seq)
		VALUES (?1,?2,'main_chat','visible','local',NULLIF(?3,''),NULLIF(?4,''),?5,?6,NULLIF(?7,0)) RETURNING event_seq`, eventKind, kind, messageID, role, string(payload), common.TimeBind(at), reserved).Scan(&seq)
	if err != nil {
		return err
	}
	if workID != "" {
		if _, err = tx.ExecContext(ctx, `INSERT INTO run_events(event_seq,work_id,kind,payload_json)
     SELECT ?1,?2,?3,?4 WHERE ?3='message.created' OR EXISTS(SELECT 1 FROM work_executions WHERE work_id=?2)`, seq, workID, kind, string(payload)); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO session_events(session_id,event_seq) VALUES(?1,?2)", sessionID, seq); err != nil {
		return err
	}
	if role == "" {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO messages(message_id,event_seq,role,body,created_at) VALUES (?1,?2,?3,?4,?5)`, messageID, seq, role, body, common.TimeBind(at)); err != nil {
		return err
	}
	if role == "user" {
		if err := supersedeConnectorContinuations(ctx, tx, sessionID, workID, seq); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, "UPDATE sessions SET updated_at=utc_now() WHERE session_id=?1", sessionID)
	return err
}

func Missing(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return recorderr.ErrNotFound
	}
	return err
}
