package transaction

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	stickerdata "github.com/dearsprout/sprout/internal/features/stickers/contract"
	widgetdata "github.com/dearsprout/sprout/internal/features/widgets/contract"
)

const ReplyCandidateProjection = `(SELECT json_object('id',c.candidate_id,'number',c.position,'title',c.title)
    FROM active_avatar_candidates c WHERE c.session_id=a.session_id AND c.artifact_id=a.artifact_id)`

// A fork can quote inherited text, but it does not own the original attachments or widgets.
const replySourceQuery = `WITH ` + SessionTranscript + `
	SELECT m.role,substr(COALESCE(m.body,''),1,?3),
	false, COALESCE(a.media_type,''), COALESCE(a.duration_ms,0), ` + ReplyCandidateProjection + `, r.cards_json,
	CASE WHEN NOT se.inherited AND m.role='assistant' AND ?4=''
		AND e.payload_json->>'$.data.text'='' THEN (SELECT ma.artifact_id FROM active_message_artifacts ma
		JOIN active_artifacts a USING(session_id,artifact_id)
		WHERE ma.session_id=?1 AND ma.event_seq=m.event_seq AND ma.position=1 AND a.deleted_at IS NULL) END
	FROM session_transcript se JOIN active_messages m USING(event_seq)
	JOIN chat_events e USING(event_seq)
	LEFT JOIN active_message_parts r ON r.session_id=?1 AND r.event_seq=m.event_seq AND NOT se.inherited
	LEFT JOIN active_message_artifacts ma ON ma.session_id=?1 AND ma.event_seq=m.event_seq AND ma.artifact_id=?4
		AND NOT se.inherited
	LEFT JOIN active_artifacts a ON a.session_id=ma.session_id AND a.artifact_id=ma.artifact_id
		AND a.deleted_at IS NULL AND a.media_type IN ('image/png','image/jpeg','video/mp4')
	WHERE m.message_id=?2 AND m.role IN ('user','assistant') AND e.visibility='visible'`

type ReplySource struct {
	Role, Body string
	ArtifactID *string
	Candidate  *chatdata.ReplyCandidate
	Widgets    []chatdata.ReplyWidget
	Stickers   []chatdata.Card
	Alarms     []chatdata.Card
	Deleted    bool
	MediaType  string
	DurationMS int64
}

func ReadReplySource(ctx context.Context, db RowQueryer, sessionID, messageID string, img *chatdata.ReplyImage, widgetID, stickerID string, limit int) (ReplySource, error) {
	var artifactID string
	if img != nil {
		artifactID = img.ArtifactID
	}
	var source ReplySource
	var refs []chatdata.Card
	err := db.QueryRowContext(ctx, replySourceQuery, sessionID, messageID, limit, artifactID).
		Scan(&source.Role, &source.Body, &source.Deleted, &source.MediaType, &source.DurationMS, common.JsonInto(&source.Candidate), common.JsonInto(&refs), &source.ArtifactID)
	for _, ref := range refs {
		if ref.Kind == "alarm" && ref.AlarmReference != nil {
			source.Alarms = append(source.Alarms, ref)
		}
		if ref.Kind == "sticker" && stickerdata.ValidID(ref.ID) && (stickerID == "" || ref.ID == stickerID) {
			source.Stickers = append(source.Stickers, ref)
		}
		if ref.Kind == "widget" && ref.SessionID == sessionID && widgetdata.ValidID(ref.ID) && (widgetID == "" || ref.ID == widgetID) {
			source.Widgets = append(source.Widgets, chatdata.ReplyWidget{ID: ref.ID, Title: ref.Title, Summary: ref.Summary})
		}
	}
	return source, err
}

func replySnapshot(ctx context.Context, tx *common.Tx, sessionID string, target chatdata.ReplyInput) (chatdata.ReplyTo, error) {
	messageID, img, widgetID, stickerID := target.MessageID, target.ReplyImage, target.WidgetID, target.StickerID
	source, err := ReadReplySource(ctx, tx, sessionID, messageID, img, widgetID, stickerID, 2048)
	if errors.Is(err, sql.ErrNoRows) {
		return chatdata.ReplyTo{}, chatdata.ErrReplySourceNotFound
	}
	if err != nil {
		return chatdata.ReplyTo{}, err
	}
	if source.Deleted || (stickerID != "" && len(source.Stickers) == 0) || (img != nil && source.MediaType == "") || (widgetID != "" && len(source.Widgets) == 0) {
		return chatdata.ReplyTo{}, chatdata.ErrReplySourceNotFound
	}
	if img != nil && !img.Matches(source.MediaType, source.DurationMS) {
		return chatdata.ReplyTo{}, chatdata.ErrInvalidReplyImage
	}
	title := "助理的消息"
	if source.Role == "user" {
		title = "你的消息"
	}
	summary := messageReferenceSummary(source.Body)
	if widgetID != "" {
		summary = source.Widgets[0].Title
	}
	if img == nil && widgetID == "" && len(source.Stickers) == 1 {
		ref := source.Stickers[0]
		label := stickerdata.Label(ref.Title)
		if stickerID != "" || strings.TrimSpace(source.Body) == label {
			stickerID = ref.ID
			summary = label
		}
	}
	target.StickerID = stickerID
	return chatdata.ReplyTo{ReplyInput: target, Title: title, Summary: summary}, nil
}

func messageReferenceSummary(body string) string {
	summary := []rune(strings.Join(strings.Fields(body), " "))
	if len(summary) > 240 {
		summary = append(summary[:240], '…')
	}
	return string(summary)
}
