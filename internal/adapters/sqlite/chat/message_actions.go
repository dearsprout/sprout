package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"strings"
	"unicode/utf8"
)

// ownVisibleMessage finds a message the session itself wrote (not a fork prefix) in an open session.
const ownVisibleMessage = `SELECT m.event_seq, m.role FROM active_messages m` + ownMessageScope
const deletableMessage = `SELECT m.event_seq, m.role,coalesce(e.payload_json->>'$.data.deliveryPart',0)=1 FROM messages m` + ownMessageScope
const ownMessageScope = ` JOIN active_session_events se USING(event_seq)
	JOIN chat_events e USING(event_seq)
	JOIN active_sessions s ON s.session_id=se.session_id
	WHERE se.session_id=?1 AND m.message_id=?2 AND e.visibility='visible'
	  AND m.role IN ('user','assistant') AND s.archived_at IS NULL`

func ownMessage(ctx context.Context, tx *common.Tx, sessionID, messageID string) (int64, string, error) {
	var seq int64
	var role string
	if err := tx.QueryRowContext(ctx, ownVisibleMessage, sessionID, messageID).Scan(&seq, &role); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, "", recorderr.ErrNotFound
		}
		return 0, "", err
	}
	return seq, role, nil
}

// SetMessageReaction records or clears the user's reaction and returns the message's current reactions.
func (s *ChatStore) SetMessageReaction(ctx context.Context, sessionID, messageID, emoji string) ([]chatdata.MessageReaction, error) {
	if !chatdata.ValidReaction(emoji) || strings.ContainsRune(emoji, 0) {
		return nil, fmt.Errorf("%w: invalid reaction", recorderr.ErrInvalid)
	}
	var reactions []chatdata.MessageReaction
	err := s.Write(ctx, func(tx *common.Tx) error {
		seq, _, err := ownMessage(ctx, tx, sessionID, messageID)
		if err != nil {
			return err
		}
		reactions, err = saveReaction(ctx, tx, sessionID, messageID, seq, "user", emoji)
		return err
	})
	return reactions, err
}

func messageReactions(ctx context.Context, tx *common.Tx, sessionID string, seq int64) ([]chatdata.MessageReaction, error) {
	rows, err := tx.QueryContext(ctx, `SELECT actor, emoji FROM active_message_reactions
		WHERE session_id=?1 AND event_seq=?2 ORDER BY actor DESC`, sessionID, seq)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (chatdata.MessageReaction, error) {
		var v chatdata.MessageReaction
		err := row.Scan(&v.Actor, &v.Emoji)
		return v, err
	})
}

// DeleteMessage hides a user message or an independently delivered result from the transcript and later model context.
// Deleting the same message again succeeds without changing anything.
func (s *ChatStore) DeleteMessage(ctx context.Context, sessionID, messageID string) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		var seq int64
		var role string
		var delivery bool
		err := tx.QueryRowContext(ctx, deletableMessage, sessionID, messageID).Scan(&seq, &role, &delivery)
		if errors.Is(err, sql.ErrNoRows) {
			return recorderr.ErrNotFound
		}
		if err != nil {
			return err
		}
		if role != "user" && !delivery {
			return fmt.Errorf("%w: message cannot be deleted", recorderr.ErrInvalid)
		}
		result, err := tx.ExecContext(ctx, `UPDATE messages SET deleted_at=utc_now() WHERE event_seq=? AND deleted_at IS NULL`, seq)
		if err != nil || common.Affected(result) == 0 {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO feed_events(kind,post_id,discussion_message_id,discussion_session_id)
			SELECT DISTINCT 'discussion_withdrawn',post_id,discussion_message_id,discussion_session_id
			FROM feed_events WHERE kind='discussion_recorded' AND discussion_session_id=?1 AND discussion_message_id=?2`,
			sessionID, messageID); err != nil {
			return err
		}
		// Every visible copy receives the same durable tombstone, including fork prefixes.
		rows, err := tx.QueryContext(ctx, `SELECT session_id FROM active_session_events WHERE event_seq=?2 UNION SELECT session_id FROM active_session_settings
			WHERE parent_session_id=?1 AND parent_event_seq >= ?2`, sessionID, seq)
		if err != nil {
			return err
		}
		var sessions []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			sessions = append(sessions, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		data, err := json.Marshal(map[string]string{"messageId": messageID})
		if err != nil {
			return err
		}
		for _, id := range sessions {
			if err := transaction.AppendEvent(ctx, tx, id, "", "message.deleted", "", "", data); err != nil {
				return err
			}
		}
		return nil
	})
}

// SearchMessages finds visible, undeleted messages in open sessions, newest first.
func (s *ChatStore) SearchMessages(ctx context.Context, query string, limit int) ([]chatdata.MessageSearchHit, error) {
	query = strings.TrimSpace(query)
	if query == "" || !utf8.ValidString(query) || utf8.RuneCountInString(query) > 200 || strings.ContainsRune(query, 0) {
		return nil, fmt.Errorf("%w: invalid search query", recorderr.ErrInvalid)
	}
	if limit < 1 || limit > 100 {
		limit = 30
	}
	pattern := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(query) + "%"
	// A short acknowledgement need not repeat the alarm title. Search the
	// saved card separately so the ordinary preview still uses the reply.
	rows, err := s.Pool.QueryContext(ctx, searchMessagesSQL, pattern, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hits := []chatdata.MessageSearchHit{}
	for rows.Next() {
		var hit chatdata.MessageSearchHit
		var body string
		if err := rows.Scan(&hit.SessionID, &hit.SessionTitle, &hit.SessionKind, &hit.IsPrimary, &hit.MessageID,
			&hit.Role, &body, common.TimeInto(&hit.CreatedAt), common.JsonInto(&hit.Cards), common.JsonInto(&hit.ReplyTo)); err != nil {
			return nil, err
		}
		hit.Snippet = chatdata.MessageSnippet(body, query, 40)
		hits = append(hits, hit)
	}
	return hits, rows.Err()
}

const searchMessagesSQL = `SELECT se.session_id, p.title, p.kind, p.is_primary, m.message_id, m.role,
			CASE WHEN m.body LIKE ?1 THEN m.body WHEN mr.cards_json IS NOT NULL THEN
				(SELECT j.value->>'title' FROM json_each(mr.cards_json) j
				 WHERE j.value->>'kind'='alarm' AND (j.value->>'title') LIKE ?1 LIMIT 1)
			END AS matched_text, m.created_at,
			(SELECT json_group_array(json(j.value)) FROM json_each(mr.cards_json) j
			 WHERE j.value->>'kind' IN ('sticker','alarm') ),` + transaction.MessageReplyProjection + `
		FROM active_session_events se
		JOIN active_sessions s ON s.session_id=se.session_id AND s.archived_at IS NULL
		JOIN active_session_settings p ON p.session_id=se.session_id
		JOIN active_messages m ON m.event_seq=se.event_seq
		JOIN chat_events e ON e.event_seq=se.event_seq
		LEFT JOIN active_message_parts mr ON mr.event_seq=m.event_seq
		WHERE e.visibility='visible' AND m.role IN ('user','assistant') AND matched_text IS NOT NULL
		ORDER BY se.event_seq DESC LIMIT ?2`
