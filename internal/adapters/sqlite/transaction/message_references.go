package transaction

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	stickerdata "github.com/dearsprout/sprout/internal/features/stickers/contract"
	widgetdata "github.com/dearsprout/sprout/internal/features/widgets/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// Keep the reply identity when a source is deleted, without replaying its text.
const MessageReplyProjection = `CASE WHEN mr.reply_to_json IS NOT NULL AND NOT EXISTS (
 SELECT 1 FROM active_messages src
 WHERE src.message_id=mr.reply_to_json->>'messageId'
) THEN json_remove(mr.reply_to_json,'$.summary') ELSE mr.reply_to_json END`

// AppendCardMessage saves the reply and ordered cards with their owning message.
func AppendCardMessage(ctx context.Context, tx *common.Tx, sessionID, workID string, message chatdata.Message) (string, error) {
	if (message.Role != "user" && message.Role != "assistant") || (len(message.Cards) == 0 && message.ReplyTo == nil) || len(message.Cards) > chatdata.MaxMessageCards {
		return "", recorderr.ErrInvalid
	}
	return appendMessageWithData(ctx, tx, sessionID, workID, message)
}

func appendMessageWithData(ctx context.Context, tx *common.Tx, sessionID, workID string, message chatdata.Message) (string, error) {
	// Keep only the final response bound to the streamed turn. Standalone
	// results share its transaction, but each gets its own action target.
	message.DeliveryPart = false
	if message.Role == "assistant" {
		var standalone, inline []chatdata.Card
		for _, card := range message.Cards {
			switch card.Kind {
			case "app", "task", "alarm", "skin", "avatar_share":
				standalone = append(standalone, card)
			default:
				inline = append(inline, card)
			}
		}
		if len(standalone) > 0 {
			message.DeliveryPart = true
			message.Cards = inline
			if len(inline) == 0 && strings.TrimSpace(message.Text) == "" && len(message.Attachments) == 0 && message.QuickReplies == nil && message.ReplyTo == nil {
				message.Cards = standalone[len(standalone)-1:]
				standalone = standalone[:len(standalone)-1]
			}
			for _, card := range standalone {
				_, err := writeMessage(ctx, tx, sessionID, "", chatdata.Message{Role: "assistant", CreatedAt: message.CreatedAt, OriginRun: workID, DeliveryPart: true, Cards: []chatdata.Card{card}})
				if err != nil {
					return "", err
				}
			}
		}
	}
	return writeMessage(ctx, tx, sessionID, workID, message)
}

func writeMessage(ctx context.Context, tx *common.Tx, sessionID, workID string, message chatdata.Message) (string, error) {
	data, err := json.Marshal(struct {
		DeliveryWorkID string                   `json:"deliveryWorkId,omitempty"`
		DeliveryPart   bool                     `json:"deliveryPart,omitempty"`
		ReplyTo        *chatdata.ReplyTo        `json:"replyTo,omitempty"`
		Cards          []chatdata.Card          `json:"cards,omitempty"`
		Attachments    []artifactsdata.Artifact `json:"attachments,omitempty"`
		QuickReplies   *chatdata.QuickReplies   `json:"quickReplies,omitempty"`
	}{DeliveryWorkID: message.OriginRun, DeliveryPart: message.DeliveryPart, ReplyTo: message.ReplyTo, Cards: message.Cards, Attachments: message.Attachments, QuickReplies: message.QuickReplies})
	if err != nil {
		return "", err
	}
	if !message.DeliveryPart && len(message.Cards)+len(message.Attachments) == 0 && message.ReplyTo == nil && message.QuickReplies == nil {
		data = nil
	}
	if message.ID == "" {
		message.ID = recorderr.NewID()
	}
	if message.CreatedAt.IsZero() {
		message.CreatedAt = time.Now()
	}
	body := messageBody(message.Text, message.Cards)
	if body == "" && len(message.Attachments) > 0 && message.Role == "assistant" {
		body = artifactsdata.Label(message.Attachments[0])
	}
	if err := appendProjectedEvent(ctx, tx, sessionID, workID, "message.created", message.Text, body, message.Role, data, message.ID, message.CreatedAt, 0); err != nil {
		return "", err
	}
	if len(message.Cards) != 0 || message.ReplyTo != nil {
		if _, err := tx.ExecContext(ctx, `INSERT INTO message_parts(session_id,event_seq,cards_json,reply_to_json)
 SELECT ?1,event_seq,?3,?4 FROM active_messages WHERE message_id=?2`, sessionID, message.ID, common.JsonArray(message.Cards), common.JsonBind(message.ReplyTo)); err != nil {
			return "", err
		}
	}
	if offer := message.QuickReplies; offer != nil {
		if _, err := tx.ExecContext(ctx, `INSERT INTO quick_replies(session_id,event_seq,options_json)
			SELECT ?1,event_seq,?3 FROM active_messages WHERE message_id=?2`, sessionID, message.ID, common.JsonArray(offer.Options)); err != nil {
			return "", err
		}
	}
	if len(message.Attachments) > 0 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO message_artifacts(session_id,event_seq,artifact_id,position)
			SELECT ?1,m.event_seq,a.value->>'id',a.key+1 FROM active_messages m, json_each(?3,'$.attachments') a
			WHERE m.message_id=?2`, sessionID, message.ID, string(data)); err != nil {
			return "", err
		}
	}
	return message.ID, nil
}

func messageBody(text string, cards []chatdata.Card) string {
	body := stickerdata.PlainText(widgetdata.PlainText(text, cards), cards)
	if strings.TrimSpace(body) != "" {
		return body
	}
	var labels []string
	for _, ref := range cards {
		if ref.Kind == "app" || ref.Kind == "task" || ref.Kind == "skin" || ref.Kind == "avatar_share" {
			labels = append(labels, ref.Title)
		}
		if ref.Kind == "alarm" {
			labels = append(labels, "[闹钟] "+ref.Title)
		}
	}
	if len(labels) > 0 {
		return strings.Join(labels, " ")
	}
	return body
}

func MergeMessageCards(groups ...[]chatdata.Card) []chatdata.Card {
	const limit = chatdata.MaxMessageCards
	var chosen []chatdata.Card
	for i := 0; len(chosen) < limit; i++ {
		before := len(chosen)
		for _, group := range groups {
			if i < len(group) && len(chosen) < limit {
				chosen = append(chosen, group[i])
			}
		}
		if len(chosen) == before {
			break
		}
	}
	return chosen
}
