package transaction

import (
	"context"
	"database/sql"
	"errors"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

// Use the selection committed by this work, even if another chat has changed
// the active portrait by the time the assistant publishes its reply.
func avatarShare(ctx context.Context, tx *common.Tx, workID string) (*chatdata.Card, error) {
	var id, session, artifact string
	err := tx.QueryRowContext(ctx, `SELECT c.candidate_id,c.session_id,c.artifact_id
        FROM work_records w JOIN active_avatar_candidates c ON c.candidate_id=json_extract(w.payload_json,'$')
        JOIN active_artifacts a USING(session_id,artifact_id) JOIN active_sessions s USING(session_id)
        WHERE w.work_id=? AND w.domain='avatar_share' AND a.deleted_at IS NULL AND a.content_sha256 IS NOT NULL AND s.archived_at IS NULL`, workID).Scan(&id, &session, &artifact)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &chatdata.Card{Kind: "avatar_share", ID: id, SessionID: session,
		ArtifactID: artifact,
		Title:      "我换了新形象", Summary: "喜欢我现在的样子吗？分享给朋友看看"}, nil
}

// MessageCardsProjection keeps snapshots intact while hiding inaccessible
// portraits, including those selected from another chat.
const MessageCardsProjection = `CASE WHEN instr(mr.cards_json,'"avatar_share"') THEN
    (SELECT json_group_array(json(j.value) ORDER BY j.key) FROM json_each(mr.cards_json) j
     WHERE j.value->>'kind'<>'avatar_share' OR EXISTS (
        SELECT 1 FROM active_artifacts a JOIN active_sessions s USING(session_id)
        WHERE a.session_id=j.value->>'sessionId' AND a.artifact_id=j.value->>'artifactId'
        AND a.deleted_at IS NULL AND a.content_sha256 IS NOT NULL AND s.archived_at IS NULL))
    ELSE mr.cards_json END`

// Whichever finishes last (the foreground reply or idle) admits exactly one
// ordinary publication. The durable notice ID survives a same-avatar repair.
func QueueAvatarPublication(ctx context.Context, tx *common.Tx, parent string) error {
	var id, candidate, session, model, outcome string
	err := tx.QueryRowContext(ctx, `SELECT m.plan_json->>'notice_id',j.candidate_id,w.session_id,coalesce(w.metadata_json->>'model',''),m.plan_json->>'outcome'
 FROM avatar_job j JOIN avatar_motion_plans m USING(candidate_id,avatar_job_id)
 JOIN active_work_items w ON w.work_id=m.plan_json->>'origin'
 JOIN active_sessions s ON w.session_id=s.session_id
 WHERE w.work_id=? AND w.status='completed' AND s.archived_at IS NULL
 AND coalesce(w.metadata_json->>'activityStopped',0)=0 AND m.plan_json->>'outcome' IN ('ready','failed')
 AND NOT EXISTS (SELECT 1 FROM active_work_items WHERE work_id=m.plan_json->>'notice_id')`, parent).Scan(&id, &candidate, &session, &model, &outcome)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var publication workdata.Work
	if err = Submit(ctx, tx, workdata.Submission{ID: id, SessionID: session, ParentID: parent, Kind: workdata.KindChat, Model: model,
		Text: "动态头像制作结果", DelegationContinuation: true, AvatarOutcome: outcome}, &publication); err != nil {
		return err
	}
	return StoreDomain(ctx, tx, id, "avatar_share", candidate)
}

// Check again inside the final message transaction, including A -> B -> A.
func AvatarPublicationCurrent(ctx context.Context, tx *common.Tx, w workdata.Work) (bool, error) {
	var current bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM avatar_job j
 JOIN avatar_motion_plans m USING(candidate_id,avatar_job_id)
 JOIN active_sessions s ON s.session_id=? AND s.archived_at IS NULL
 WHERE m.plan_json->>'notice_id'=? AND m.plan_json->>'origin'=? AND m.plan_json->>'outcome'=?)`, w.SessionID, w.ID, w.ParentID, w.AvatarOutcome).Scan(&current)
	return current, err
}
