package work

import (
	"context"
	"path"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

// HistoryForWork projects the published answer from its Run. The visible
// event is the publication boundary: a draft later suppressed or rewritten by
// the host must never become context. Input, interim bubbles, voice revisions,
// forks and cancellation notices belong to the public conversation stream.
func (s *WorkStore) HistoryForWork(ctx context.Context, work workdata.Work, limit int) ([]chatdata.Message, error) {
	if limit < 1 || limit > 1000 {
		limit = 100
	}
	rows, err := s.Pool.QueryContext(ctx, `WITH `+transaction.SessionTranscript+`, current AS (
		SELECT w.created_at, w.acceptance_seq, w.agent_id
		FROM active_work_items w
		WHERE w.session_id=?1 AND w.work_id=?2
	), recent AS (
		SELECT m.message_id,m.event_seq,m.role role,COALESCE(prior.work_id,'') origin_run,
		CASE WHEN instr(mr.cards_json,'"sticker"') THEN COALESCE(m.body,'') WHEN answer.item_json->>'$.Message.Role'='assistant' AND e.payload_json->>'$.data.text'<>''
		        AND answer.item_json->>'$.Message.Parts[0].Text'=e.payload_json->>'$.data.text'
		     THEN answer.item_json->>'$.Message.Parts[0].Text' ELSE COALESCE(m.body,'') END body,m.created_at,
		`+transaction.MessageReplyProjection+` AS reply,COALESCE(mr.cards_json,'[]') AS cards,
		CASE WHEN se.inherited THEN '[]' ELSE `+transaction.MessageAttachmentsProjection+` END AS attachments,
		se.inherited,
		CASE WHEN se.inherited AND m.role='user' THEN 'forked_context'
			WHEN m.role='assistant' AND e.payload_json->'data'->>'workReport'='cancellation' THEN 'cancelled_report'
			WHEN vt.metadata_json->>'status'='interrupted' THEN 'interrupted'
			WHEN prior.kind='chat' AND prior.status IN ('failed','cancelled') THEN prior.status ELSE '' END turn_state,
		CASE WHEN se.inherited THEN NULL WHEN prior.kind='chat' THEN prior.created_at ELSE m.created_at END sort_time,
		CASE WHEN NOT se.inherited THEN COALESCE(prior.work_id,'') END sort_id,
		CASE WHEN se.inherited OR m.role='user' THEN 0 ELSE 1 END sort_role
		FROM session_transcript se
		JOIN chat_events e USING(event_seq)
		JOIN active_messages m USING(event_seq)
		LEFT JOIN voice_turns vt ON vt.message_id=m.message_id
		LEFT JOIN active_message_parts mr ON mr.session_id=?1 AND mr.event_seq=m.event_seq AND NOT se.inherited
		LEFT JOIN active_work_items prior ON prior.work_id=CASE WHEN NOT se.inherited THEN COALESCE(NULLIF(e.payload_json->>'workId',''),e.payload_json->>'$.data.deliveryWorkId') END
		LEFT JOIN run_cursors rc ON rc.run_id=prior.work_id
		    AND prior.status='completed' AND prior.kind='chat' AND m.role='assistant'
		    AND vt.message_id IS NULL
		LEFT JOIN run_items answer ON answer.run_id=rc.run_id AND answer.item_seq=rc.cursor_json->>'$.FinalSeq'
		CROSS JOIN current now
		WHERE (NOT se.inherited OR m.body<>'' OR e.payload_json->>'$.data.cards[0].kind' IS NOT 'browser_run')
		AND COALESCE(vt.metadata_json->>'status','')<>'streaming' AND (se.inherited OR
			(prior.kind='chat' AND prior.agent_id=now.agent_id AND prior.acceptance_seq<now.acceptance_seq
			  AND (prior.status='completed' OR (prior.status IN ('failed','cancelled') AND m.role='user')
			    OR (prior.status='cancelled' AND m.role='assistant' AND e.payload_json->'data'->>'workReport'='cancellation')))
			OR (COALESCE(prior.kind,'')<>'chat' AND m.created_at<=now.created_at))
		ORDER BY se.inherited,sort_time DESC,sort_id DESC,sort_role DESC,m.event_seq DESC LIMIT ?3
	)
	SELECT message_id,event_seq,role,origin_run,body,created_at,turn_state,reply,cards,attachments,
		COALESCE(a.path,''),COALESCE(a.media_type,''),COALESCE(a.duration_ms,0),`+transaction.ReplyCandidateProjection+`
	FROM recent LEFT JOIN active_artifacts a ON a.session_id=?1 AND a.deleted_at IS NULL
		AND a.artifact_id=recent.reply->>'artifactId'
	ORDER BY inherited DESC,sort_time,sort_id,sort_role,event_seq`,
		work.SessionID, work.ID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	history := []chatdata.Message{}
	for rows.Next() {
		var msg chatdata.Message
		var candidate *chatdata.ReplyCandidate
		if err := rows.Scan(&msg.ID, &msg.Seq, &msg.Role, &msg.OriginRun, &msg.Text, common.TimeInto(&msg.CreatedAt), &msg.TurnState, common.JsonInto(&msg.ReplyTo), common.JsonInto(&msg.Cards), common.JsonInto(&msg.Attachments),
			&msg.ReplyAttachment.Path, &msg.ReplyAttachment.MediaType, &msg.ReplyAttachment.DurationMS, common.JsonInto(&candidate)); err != nil {
			return nil, err
		}
		if msg.ReplyTo != nil && msg.ReplyTo.ReplyImage != nil {
			msg.ReplyTo.Candidate = candidate
		}
		refs := msg.Cards[:0]
		for _, ref := range msg.Cards {
			if ref.Kind == "avatar_share" {
				continue
			}
			refs = append(refs, ref)
		}
		msg.Cards = refs
		for index := range msg.Attachments {
			msg.Attachments[index].Name = path.Base(msg.Attachments[index].Path)
		}
		history = append(history, msg)
	}
	return history, rows.Err()
}

func (s *WorkStore) WorkMessageAttachments(ctx context.Context, work workdata.Work) ([]artifactsdata.Artifact, error) {
	var attachments []artifactsdata.Artifact
	err := s.Pool.QueryRowContext(ctx, `SELECT `+transaction.MessageAttachmentsProjection+`
		FROM work_executions x JOIN active_work_items w USING(work_id)
		JOIN active_messages m ON m.message_id=x.input_message_id
		WHERE w.session_id=?1 AND w.work_id=?2`, work.SessionID, work.ID).Scan(common.JsonInto(&attachments))
	for index := range attachments {
		attachments[index].Name = path.Base(attachments[index].Path)
	}
	return attachments, transaction.Missing(err)
}
