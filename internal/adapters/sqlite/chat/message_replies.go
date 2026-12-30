package chat

import (
	"context"
	"database/sql"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const workMessageParts = ` FROM work_executions x
  JOIN active_work_items w USING(work_id)
  JOIN active_messages m ON m.message_id=x.input_message_id
  JOIN active_message_parts r ON r.event_seq=m.event_seq AND r.session_id=w.session_id
  WHERE w.work_id=?1 AND w.session_id=?2`

func (s *ChatStore) WorkMessageCards(ctx context.Context, work workdata.Work) ([]chatdata.Card, error) {
	var cards []chatdata.Card
	err := s.Pool.QueryRowContext(ctx, "SELECT r.cards_json"+workMessageParts, work.ID, work.SessionID).Scan(common.JsonInto(&cards))
	return cards, transaction.Missing(err)
}

// MessageReplyContext uses the reference already saved on this work's input message.
func (s *ChatStore) MessageReplyContext(ctx context.Context, work workdata.Work) (chatdata.ReplyContext, string, error) {
	var ref *chatdata.ReplyTo
	err := s.Pool.QueryRowContext(ctx, "SELECT r.reply_to_json"+workMessageParts, work.ID, work.SessionID).Scan(common.JsonInto(&ref))
	if err != nil {
		return chatdata.ReplyContext{}, "", transaction.Missing(err)
	}
	if ref == nil || work.ReplyTo == nil || ref.MessageID != work.ReplyTo.MessageID {
		return chatdata.ReplyContext{}, "", recorderr.ErrNotFound
	}
	source, err := transaction.ReadReplySource(ctx, s.Pool, work.SessionID, ref.MessageID, ref.ReplyImage, ref.WidgetID, ref.StickerID, 12000)
	reply := chatdata.ReplyContext{ReplyTo: *ref, Widgets: source.Widgets, Stickers: source.Stickers, Alarms: source.Alarms}
	if source.ArtifactID != nil {
		source.Body += "\nartifact:" + *source.ArtifactID
	}
	if source.MediaType == "" {
		reply.ReplyImage = nil
	} else {
		reply.Candidate = source.Candidate
	}
	if errors.Is(err, sql.ErrNoRows) {
		reply.Summary = ""
		return reply, "", nil
	}
	if source.Deleted {
		reply.Summary = ""
	}
	return reply, source.Body, err
}
