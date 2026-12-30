package contract

import (
	"encoding/json"
	"strings"

	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	stickerdata "github.com/dearsprout/sprout/internal/features/stickers/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
)

func ConversationHistory(messages []chatdata.Message) []runagent.Item {
	history := make([]runagent.Item, 0, len(messages))
	for _, m := range messages {
		role := "assistant"
		if m.Role == "user" {
			role = "user"
		}
		text := stickerdata.PlainText(m.Text, m.Cards)
		if role == "assistant" {
			for _, a := range m.Attachments {
				if a.Choice != nil {
					continue
				}
				if text == artifactsdata.Label(a) {
					text = ""
				}
				label := artifactsdata.Label(a) + " (artifact:" + a.ID + ")"
				if strings.HasPrefix(a.MediaType, "audio/") {
					label = artifactsdata.AudioLabel(a)
				}
				if a.Status == artifactsdata.ArtifactDeleted {
					label = artifactsdata.Label(a) + "（已删除）"
				}
				text = strings.TrimSpace(text + "\n" + label)
			}
		}
		switch m.TurnState {
		case "failed":
			text = "Earlier user message (execution failed):\n" + text
		case "cancelled":
			text = "Earlier user message (execution was cancelled):\n" + text
		case "cancelled_report":
			text = "Earlier execution report after cancellation (do not repeat actions without checking their results and a new request):\n" + text
		case "forked_context":
			text = "Earlier user message (inherited from the source conversation):\n" + text
		}
		if m.BrowserCard() {
			text = "已在聊天里显示浏览器卡片。"
		}
		if len(m.Cards) > 0 || m.ReplyTo != nil {
			refs := make([]any, 0, len(m.Cards)+1)
			if m.ReplyTo != nil {
				refs = append(refs, m.ReplyTo)
			}
			for _, ref := range m.Cards {
				if ref.Kind == "sticker" {
					refs = append(refs, stickerdata.Metadata{ID: ref.ID, Title: ref.Title, Description: ref.Summary})
				} else {
					refs = append(refs, ref)
				}
			}
			data, err := json.Marshal(refs)
			if err == nil {
				text += "\n\nReferenced records (quoted content):\n" + string(data)
			}
		}
		message := runagent.Text(runagent.Source(role), text).WithQuoted(m.BrowserCard())
		if role == "user" {
			message.AttachmentRefs = m.Attachments
		}
		history = append(history, message)
	}
	return History(history)
}

// ThreadInput matches ConversationHistory's unchanged suffix. Retain source
// identifiers for the excerpt as well, without storing another copy of text.
func ThreadInput(key string, messages []chatdata.Message) *runagent.ThreadInput {
	in := &runagent.ThreadInput{Key: key, Recent: min(len(messages), RecentMessages)}
	for _, m := range messages {
		in.History = append(in.History, runagent.ThreadEntry{Seq: m.Seq, RunID: m.OriginRun})
	}
	return in
}
