package transaction

import (
	"context"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	data "github.com/dearsprout/sprout/internal/features/stickers/contract"
)

// A sticker can enter describing only at creation. Even restoring the same
// content cannot restart recognition. Only the transition out of describing
// finalizes snapshots, so subsequent edits never change published messages.
func FinishStickerDescription(ctx context.Context, tx *common.Tx, sticker data.Sticker) error {
	// Each source precedes its replies. Visit each message once, including
	// when the same message both quotes and sends this sticker.
	rows, err := tx.QueryContext(ctx, `WITH sources AS MATERIALIZED (
		SELECT r.event_seq,m.message_id FROM active_message_parts r JOIN active_messages m USING(event_seq)
		WHERE instr(r.cards_json,?1)>0 AND EXISTS(SELECT 1 FROM json_each(r.cards_json) j
			WHERE j.value->>'kind'='sticker' AND j.value->>'id'=?1)
	), affected AS (
		SELECT event_seq FROM sources UNION
		SELECT r.event_seq FROM active_message_parts r
  WHERE r.reply_to_json->>'messageId' IN (SELECT message_id FROM sources)
	)
	SELECT r.session_id,m.event_seq,m.message_id,coalesce(e.payload_json->>'$.data.text',''),r.cards_json,r.reply_to_json
	FROM affected JOIN active_message_parts r USING(event_seq)
	JOIN active_messages m USING(event_seq) JOIN chat_events e USING(event_seq)
	ORDER BY m.event_seq`, sticker.ID)
	if err != nil {
		return err
	}
	type snapshot struct {
		session string
		chat.Message
	}
	messages, err := common.CollectRows(rows, func(row common.Scanner) (snapshot, error) {
		var v snapshot
		err := row.Scan(&v.session, &v.Seq, &v.ID, &v.Text, common.JsonInto(&v.Cards), common.JsonInto(&v.ReplyTo))
		return v, err
	})
	if err != nil {
		return err
	}
	summaries := make(map[string]string)
	for _, m := range messages {
		changed, direct := false, false
		for i := range m.Cards {
			ref := &m.Cards[i]
			switch ref.Kind {
			case "sticker":
				if ref.ID == sticker.ID {
					direct = true
					if ref.Title != sticker.Title || ref.Summary != sticker.Description {
						ref.Title, ref.Summary = sticker.Title, sticker.Description
						changed = true
					}
				}
			}
		}
		if ref := m.ReplyTo; ref != nil && ref.WidgetID == "" && (ref.StickerID == "" || ref.StickerID == sticker.ID) {
			if summary, ok := summaries[ref.MessageID]; ok {
				if ref.StickerID != "" {
					summary = data.Label(sticker.Title)
				}
				if ref.Summary != summary {
					ref.Summary = summary
					changed = true
				}
			}
		}
		if direct {
			body := messageBody(m.Text, m.Cards)
			summaries[m.ID] = messageReferenceSummary(body)
			if _, err := tx.ExecContext(ctx, "UPDATE messages SET body=?1 WHERE event_seq=?2 AND body<>?1", body, m.Seq); err != nil {
				return err
			}
		}
		if !changed {
			continue
		}
		if _, err := tx.ExecContext(ctx, "UPDATE message_parts SET cards_json=?,reply_to_json=? WHERE event_seq=?", common.JsonArray(m.Cards), common.JsonBind(m.ReplyTo), m.Seq); err != nil {
			return err
		}
		if err := MessageUpdated(ctx, tx, m.session, "", m.ID, nil); err != nil {
			return err
		}
	}
	return updateStickerInputs(ctx, tx, sticker)
}

func updateStickerInputs(ctx context.Context, tx *common.Tx, sticker data.Sticker) error {
	rows, err := tx.QueryContext(ctx, "SELECT request_id,original_text FROM work_input_stickers WHERE sticker_id=?", sticker.ID)
	if err != nil {
		return err
	}
	type input struct{ id, text string }
	inputs, err := common.CollectRows(rows, func(row common.Scanner) (input, error) {
		var v input
		err := row.Scan(&v.id, &v.text)
		return v, err
	})
	if err != nil {
		return err
	}
	for _, v := range inputs {
		if _, err := tx.ExecContext(ctx, "UPDATE work_inputs SET text=? WHERE request_id=?", data.InputText(v.text, sticker.Reference()), v.id); err != nil {
			return err
		}
	}
	return nil
}
