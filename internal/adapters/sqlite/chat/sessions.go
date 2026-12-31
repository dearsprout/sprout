package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"path"
	"strings"
)

const sessionInventoryOrder = ` ORDER BY (p.pinned_at IS NOT NULL) DESC, p.position ASC NULLS FIRST,
	p.pinned_at DESC NULLS LAST, s.updated_at DESC, s.session_id`

func (s *ChatStore) CreateSession(ctx context.Context, input chatdata.SessionInput) (chatdata.Session, error) {
	input, err := normalizeSessionInput(input)
	if err != nil {
		return chatdata.Session{}, err
	}
	var session chatdata.Session
	err = s.Write(ctx, func(tx *common.Tx) error {
		var created bool
		var err error
		session, created, err = transaction.CreateSession(ctx, tx, input)
		if err != nil || !created {
			return err
		}
		return transaction.AppendSessionEvent(ctx, tx, session, "created")
	})
	return session, err
}

func normalizeSessionInput(input chatdata.SessionInput) (chatdata.SessionInput, error) {
	if input.ID == "" {
		input.ID = recorderr.NewID()
	}
	if input.Kind == "" {
		input.Kind = chatdata.SessionChat
	}
	if !input.Kind.Valid() {
		return chatdata.SessionInput{}, fmt.Errorf("%w: invalid session kind", recorderr.ErrInvalid)
	}
	if input.Kind == chatdata.SessionSideChat {
		if input.Mode == "" {
			input.Mode = chatdata.SessionFresh
		}
		switch input.Mode {
		case chatdata.SessionFresh:
			if input.SourceSessionID != "" || input.SourceMessageID != "" {
				return chatdata.SessionInput{}, fmt.Errorf("%w: a fresh side chat cannot specify a source", recorderr.ErrInvalid)
			}
		case chatdata.SessionFork:
			if input.SourceSessionID == "" || input.SourceSessionID == input.ID {
				return chatdata.SessionInput{}, fmt.Errorf("%w: a fork needs a different source session", recorderr.ErrInvalid)
			}
		default:
			return chatdata.SessionInput{}, fmt.Errorf("%w: invalid side chat mode", recorderr.ErrInvalid)
		}
	} else if input.Mode != "" || input.SourceSessionID != "" || input.SourceMessageID != "" {
		return chatdata.SessionInput{}, fmt.Errorf("%w: only side chats accept mode and source", recorderr.ErrInvalid)
	}
	if strings.TrimSpace(input.Title) == "" {
		switch input.Kind {
		case chatdata.SessionSideChat:
			input.Title = "新旁聊"
		case chatdata.SessionApp:
			input.Title = "新应用"
		default:
			input.Title = "新会话"
		}
	}

	return input, nil
}

func (s *ChatStore) Sessions(ctx context.Context, kind chatdata.SessionKind) ([]chatdata.Session, error) {
	return s.SessionsByView(ctx, kind, false)
}

func (s *ChatStore) SessionsByView(ctx context.Context, kind chatdata.SessionKind, archived bool) ([]chatdata.Session, error) {
	if kind != "" && !kind.Valid() {
		return nil, fmt.Errorf("%w: invalid session kind", recorderr.ErrInvalid)
	}
	rows, err := s.Pool.QueryContext(ctx, transaction.SessionSelect+`
		WHERE (s.archived_at IS NOT NULL)=?2 AND (?1='' OR p.kind=?1)`+sessionInventoryOrder, kind, archived)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []chatdata.Session{}
	for rows.Next() {
		session, err := transaction.ScanSession(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, session)
	}
	return list, rows.Err()
}

// The same columns and scanner project history, anchored windows and
// all message events. Resolve mutable fields in one SQLite snapshot.
const messageColumns = `
 COALESCE(m.message_id,''),COALESCE(m.event_seq,0),COALESCE(m.role,''),
 COALESCE(CASE WHEN NOT se.inherited AND m.deleted_at IS NULL THEN original.payload_json->>'$.data.text' END,m.body,''),
 m.created_at,qr.options_json,COALESCE(qr.selected_option_id,''),` + transaction.MessageReplyProjection + `,` + transaction.MessageCardsProjection + `,
 CASE WHEN NOT se.inherited AND m.event_seq IS NOT NULL THEN ` + transaction.MessageAttachmentsProjection + ` END,
 CASE WHEN NOT se.inherited AND m.event_seq IS NOT NULL THEN (SELECT json_group_array(json_object('actor',r.actor,'emoji',r.emoji) ORDER BY r.actor DESC)
 FROM active_message_reactions r WHERE r.session_id=?1 AND r.event_seq=m.event_seq) END,
 m.deleted_at IS NOT NULL,se.inherited,
 NOT se.inherited AND coalesce(original.payload_json->>'$.data.deliveryPart',0)=1,
 (SELECT metadata_json FROM voice_turns v WHERE v.message_id=m.message_id)`

const messageJoins = `
 LEFT JOIN chat_events original ON original.event_seq=m.event_seq
 LEFT JOIN active_quick_replies qr ON qr.session_id=?1 AND qr.event_seq=m.event_seq AND NOT se.inherited
 LEFT JOIN active_message_parts mr ON mr.session_id=?1 AND mr.event_seq=m.event_seq AND NOT se.inherited`

const messageWindowProjection = " SELECT " + messageColumns +
	" FROM message_window se JOIN message_history m USING(event_seq)" + messageJoins + " ORDER BY m.event_seq"

// SessionEventCursor returns the highest safe event sequence for subscribing
// right after reading the latest messages. Idle chats return the visible event
// head so cold start skips historical replay; active or latest-failed chat
// turns rewind to just before their earliest visible event.
func (s *ChatStore) SessionEventCursor(ctx context.Context, sessionID string) (int64, error) {
	var seq int64
	err := s.Pool.QueryRowContext(ctx, `WITH needed AS (
		SELECT work_id FROM active_work_items
		WHERE session_id=?1 AND kind IN `+common.ChatKinds+` AND status IN ('queued','running')
		UNION
		SELECT work_id FROM (
			SELECT work_id,status FROM active_work_items
			WHERE session_id=?1 AND kind IN `+common.ChatKinds+`
			ORDER BY updated_at DESC,work_id DESC LIMIT 1
		) WHERE status='failed'
	), head AS (
		SELECT COALESCE((
			SELECT se.event_seq FROM active_session_events se JOIN chat_events e USING(event_seq)
			WHERE se.session_id=?1 AND e.visibility='visible' AND coalesce(e.payload_json->>'deferred',0)=0
			ORDER BY se.event_seq DESC LIMIT 1
		),0) AS seq
	), rewind AS (
		SELECT MIN(r.event_seq)-1 AS seq FROM needed n
		JOIN run_events r ON r.work_id=n.work_id
		JOIN active_session_events se ON se.session_id=?1 AND se.event_seq=r.event_seq
		JOIN chat_events e ON e.event_seq=r.event_seq
		WHERE e.visibility='visible' AND coalesce(e.payload_json->>'deferred',0)=0
	)
	SELECT CASE WHEN rewind.seq IS NOT NULL AND rewind.seq<head.seq THEN MAX(0,rewind.seq) ELSE head.seq END
	FROM head,rewind`, sessionID).Scan(&seq)
	return seq, err
}

func (s *ChatStore) Messages(ctx context.Context, sessionID string, limit int) ([]chatdata.Message, error) {
	if limit < 1 || limit > 1000 {
		limit = 100
	}
	return s.queryMessages(ctx, `WITH `+transaction.SessionTranscript+`, message_window AS (
		SELECT se.event_seq,se.inherited
		FROM session_transcript se JOIN message_history m USING(event_seq)
		JOIN chat_events e USING(event_seq) WHERE e.visibility='visible'
		ORDER BY m.event_seq DESC LIMIT ?2
	)`+messageWindowProjection, sessionID, limit)
}

// MessagesAround reads a bounded, contiguous slice of the visible conversation.
// On either side it takes the closest messages first, preferring older on a tie.
func (s *ChatStore) MessagesAround(ctx context.Context, sessionID, messageID string, limit int) ([]chatdata.Message, error) {
	if limit < 1 || limit > 1000 {
		return nil, fmt.Errorf("%w: invalid history limit", recorderr.ErrInvalid)
	}
	messages, err := s.queryMessages(ctx, `WITH `+transaction.SessionTranscript+`, visible_messages AS NOT MATERIALIZED (
		SELECT se.event_seq,se.inherited,m.message_id
		FROM session_transcript se JOIN message_history m USING(event_seq) JOIN chat_events e USING(event_seq)
		WHERE e.visibility='visible'
	), anchor AS (
		SELECT event_seq,inherited FROM visible_messages WHERE message_id=?3
		AND EXISTS (SELECT 1 FROM active_sessions WHERE session_id=?1 AND archived_at IS NULL)
	), older AS (
		SELECT v.event_seq,v.inherited FROM anchor a JOIN visible_messages v ON v.event_seq<a.event_seq
		ORDER BY v.event_seq DESC LIMIT (?2-1)
	), newer AS (
		SELECT v.event_seq,v.inherited FROM anchor a JOIN visible_messages v ON v.event_seq>a.event_seq
		ORDER BY v.event_seq LIMIT (?2-1)
	), candidates AS (
		SELECT event_seq,inherited,0 AS distance FROM anchor
		UNION ALL SELECT event_seq,inherited,2*row_number() OVER (ORDER BY event_seq DESC)-1 FROM older
		UNION ALL SELECT event_seq,inherited,2*row_number() OVER (ORDER BY event_seq) FROM newer
	), message_window AS (
		SELECT event_seq,inherited FROM candidates ORDER BY distance LIMIT ?2
	)`+messageWindowProjection, sessionID, limit, messageID)
	if err == nil && len(messages) == 0 {
		return nil, recorderr.ErrNotFound
	}
	return messages, err
}

func (s *ChatStore) queryMessages(ctx context.Context, query string, args ...any) ([]chatdata.Message, error) {
	rows, err := s.Pool.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (chatdata.Message, error) { return projectMessage(row) })
}

func projectMessage(row common.Scanner, prefix ...any) (chatdata.Message, error) {
	var m chatdata.Message
	var options []byte
	var selected string
	err := row.Scan(append(prefix, &m.ID, &m.Seq, &m.Role, &m.Text, common.TimeInto(&m.CreatedAt), &options, &selected,
		common.JsonInto(&m.ReplyTo), common.JsonInto(&m.Cards), common.JsonInto(&m.Attachments), common.JsonInto(&m.Reactions),
		&m.Deleted, &m.Inherited, &m.DeliveryPart, common.JsonInto(&m.Voice))...)
	if err != nil {
		return chatdata.Message{}, err
	}
	if m.Deleted {
		return chatdata.Message{ID: m.ID, Seq: m.Seq, Role: m.Role, CreatedAt: m.CreatedAt, Inherited: m.Inherited, Deleted: true}, nil
	}
	if len(options) > 0 {
		m.QuickReplies = &chatdata.QuickReplies{SelectedID: selected}
		if err := json.Unmarshal(options, &m.QuickReplies.Options); err != nil {
			return chatdata.Message{}, err
		}
	}
	for i := range m.Attachments {
		m.Attachments[i].Name = path.Base(m.Attachments[i].Path)
	}
	return m, nil
}

func (s *ChatStore) Events(ctx context.Context, sessionID string, after int64, limit int) ([]chatdata.Event, error) {
	if limit < 1 || limit > 1000 {
		limit = 200
	}
	rows, err := s.Pool.QueryContext(ctx, `WITH page AS MATERIALIZED (
  SELECT e.event_seq,e.event_name,e.created_at,e.payload_json,e.message_id,false AS inherited
  FROM active_session_events own JOIN chat_events e USING(event_seq)
  WHERE own.session_id=?1 AND own.event_seq>?2 AND e.visibility='visible'
  AND coalesce(e.payload_json->>'deferred',0)=0
  AND (e.event_name NOT IN ('message.created','message.updated') OR EXISTS (
    SELECT 1 FROM message_history src JOIN chat_events orig USING(event_seq)
    JOIN active_session_events owner USING(event_seq)
    WHERE src.message_id=e.message_id AND owner.session_id=?1 AND orig.visibility='visible'))
  ORDER BY own.event_seq LIMIT ?3
 )
 SELECT se.event_seq,se.event_name,se.created_at,coalesce(se.payload_json->>'workId',''),
 CASE WHEN se.event_name NOT IN ('message.created','message.updated') THEN se.payload_json->'data' END,
 `+messageColumns+`
 FROM page se LEFT JOIN message_history m ON se.event_name IN ('message.created','message.updated')
 AND m.message_id=se.message_id
 `+messageJoins+` ORDER BY se.event_seq`, sessionID, after, limit)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (chatdata.Event, error) {
		var event chatdata.Event
		var data []byte
		msg, err := projectMessage(row, &event.Seq, &event.Type, common.TimeInto(&event.CreatedAt), &event.WorkID, &data)
		if err != nil {
			return event, err
		}
		event.Data = data
		if event.Type == "message.created" || event.Type == "message.updated" {
			if msg.ID == "" {
				return event, fmt.Errorf("event %d has no visible message", event.Seq)
			}
			event.Data, err = json.Marshal(msg)
		}
		return event, err
	})
}
