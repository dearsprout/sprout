package chat

import (
	"context"
	"strings"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	w "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

// React accepts only the current session's visible user messages. A queued
// future turn must not change the default target of the current reply.
func (s *ChatStore) React(ctx context.Context, work w.Work, id, emoji string) (string, error) {
	if !work.ForegroundText() || !chatdata.ValidReaction(emoji) || strings.ContainsRune(emoji, 0) {
		return "", record.ErrInvalid
	}
	err := s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
			return err
		}
		var seq int64
		err := tx.QueryRowContext(ctx, `SELECT m.message_id,m.event_seq FROM active_session_events se JOIN active_messages m USING(event_seq)
 JOIN chat_events e USING(event_seq) JOIN active_sessions s ON s.session_id=se.session_id
 WHERE se.session_id=?1 AND s.archived_at IS NULL AND m.role='user' AND e.visibility='visible'
 AND (?2='' OR m.message_id=?2) AND `+transaction.ForegroundMessage+`
 AND m.event_seq<=(SELECT max(event_seq) FROM run_events WHERE work_id=?3 AND kind='message.created')
 ORDER BY m.event_seq DESC LIMIT 1`, work.SessionID, id, work.ID).Scan(&id, &seq)
		if err != nil {
			return transaction.Missing(err)
		}
		_, err = saveReaction(ctx, tx, work.SessionID, id, seq, "assistant", emoji)
		return err
	})
	return id, err
}

func saveReaction(ctx context.Context, tx *common.Tx, session, id string, seq int64, actor, emoji string) ([]chatdata.MessageReaction, error) {
	var changed int64
	if emoji == "" {
		res, err := tx.ExecContext(ctx, `DELETE FROM message_reactions WHERE session_id=?1 AND event_seq=?2 AND actor=?3`, session, seq, actor)
		if err != nil {
			return nil, err
		}
		changed = common.Affected(res)
	} else {
		res, err := tx.ExecContext(ctx, `INSERT INTO message_reactions(session_id,event_seq,actor,emoji) VALUES(?,?,?,?)
 ON CONFLICT(session_id,event_seq,actor) DO UPDATE SET emoji=excluded.emoji, updated_at=utc_now() WHERE emoji<>excluded.emoji`, session, seq, actor, emoji)
		if err != nil {
			return nil, err
		}
		changed = common.Affected(res)
	}
	reactions, err := messageReactions(ctx, tx, session, seq)
	if err != nil || changed == 0 {
		return reactions, err
	}
	return reactions, transaction.MessageUpdated(ctx, tx, session, "", id, &chatdata.MessageReaction{Actor: actor, Emoji: emoji})
}

// Use event sequence boundaries, so retries see the same input and no
// reaction is reintroduced as a separate request or a later instruction.
func (s *ChatStore) ReactionContext(ctx context.Context, work w.Work) ([]chatdata.ReactionReference, error) {
	if !work.ForegroundText() {
		return nil, nil
	}
	rows, err := s.Pool.QueryContext(ctx, `WITH current_turn AS (
 SELECT m.event_seq AS hi FROM work_executions x JOIN active_messages m ON m.message_id=x.input_message_id WHERE x.work_id=?1
 ),previous_turn AS (
 SELECT coalesce(max(m.event_seq),0) AS lo FROM active_session_events se JOIN active_messages m USING(event_seq), current_turn
 WHERE se.session_id=?2 AND m.role='user' AND m.event_seq<hi AND `+transaction.ForegroundMessage+`
 ),changes AS (
 SELECT e.message_id AS id,e.payload_json->>'$.reaction.emoji' AS emoji,e.event_seq,
 row_number() OVER(PARTITION BY e.message_id ORDER BY e.event_seq DESC) AS n
 FROM active_session_events se JOIN chat_events e USING(event_seq),current_turn,previous_turn
 WHERE se.session_id=?2 AND e.event_seq>lo AND e.event_seq<hi AND e.event_name='message.updated' AND e.payload_json->>'$.reaction.actor'='user'
 )
 SELECT c.id,c.emoji FROM changes c JOIN active_messages m ON m.message_id=c.id
 WHERE c.n=1 AND c.emoji<>'' AND m.role='assistant'
 ORDER BY c.event_seq DESC LIMIT 32`, work.ID, work.SessionID)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(r common.Scanner) (chatdata.ReactionReference, error) {
		var ref chatdata.ReactionReference
		err := r.Scan(&ref.MessageID, &ref.Emoji)
		return ref, err
	})
}
