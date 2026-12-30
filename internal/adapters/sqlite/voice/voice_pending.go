package voice

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	voice "github.com/dearsprout/sprout/internal/features/voice/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func queueVoiceEvent(ctx context.Context, tx *common.Tx, c voice.Session, e voice.Event) error {
	// Reject an oversized stream before committing it. An unreplayable queue
	// would otherwise block both hangup and the next daemon startup.
	if e.Type == "assistant.delta" {
		var size int
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(length(CAST(event_json->>'Text' AS BLOB))),0)
			FROM voice_pending_events WHERE call_id=? AND user_item_id=? AND response_id=?
			AND event_json->>'Type'='assistant.delta' AND event_json->>'ItemID'=? AND event_json->>'ContentIndex'=?`,
			c.CallID, e.UserItemID, e.ResponseID, e.ItemID, e.ContentIndex).Scan(&size); err != nil {
			return err
		}
		if size+len(e.Text) > MaxVoiceTextBytes {
			return recorderr.ErrInvalid
		}
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO voice_pending_events(call_id,user_item_id,response_id,event_json) VALUES(?,?,?,?)`,
		c.CallID, e.UserItemID, e.ResponseID, string(raw))
	return err
}

// An empty item drains the whole call on hangup or recovery.
func flushVoicePending(ctx context.Context, tx *common.Tx, c voice.Session, item string) error {
	const filter = ` WHERE call_id=? AND (?='' OR user_item_id=?)`
	rows, err := tx.QueryContext(ctx, `SELECT event_json FROM voice_pending_events`+filter+` ORDER BY arrival_seq`, c.CallID, item, item)
	if err != nil {
		return err
	}
	defer rows.Close()
	var pending []voice.Event
	for rows.Next() {
		var raw []byte
		var e voice.Event
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &e); err != nil {
			return err
		}
		pending = append(pending, e)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, e := range pending {
		if err := projectVoiceEvent(ctx, tx, c, e); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM voice_pending_events`+filter, c.CallID, item, item)
	return err
}

// If ASR timed out or failed, leave one unused sequence number immediately
// before the first reply. BEGIN IMMEDIATE serializes writers. The explicit
// assistant insert advances AUTOINCREMENT without editing sqlite_sequence.
// Late ASR fills the gap and publishes a fresh message.created past the SSE
// cursor. Neither an empty message nor a change to a published seq is needed.
func voiceMessageSeq(ctx context.Context, tx *common.Tx, c voice.Session, e voice.Event) (int64, error) {
	var seq int64
	var err error
	switch {
	case e.Type == "user.final":
		err = tx.QueryRowContext(ctx, `SELECT reserved_seq FROM voice_inputs
			WHERE call_id=? AND user_item_id=? AND reserved_seq IS NOT NULL`, c.CallID, e.ItemID).Scan(&seq)
	case e.UserItemID != "":
		err = tx.QueryRowContext(ctx, `UPDATE voice_inputs
			SET reserved_seq=COALESCE((SELECT seq FROM sqlite_sequence WHERE name='chat_events'),0)+1
			WHERE call_id=? AND user_item_id=? AND has_text=0 AND reserved_seq IS NULL
			RETURNING reserved_seq+1`, c.CallID, e.UserItemID).Scan(&seq)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return seq, err
}
