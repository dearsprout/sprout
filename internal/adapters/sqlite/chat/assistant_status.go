package chat

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

const AssistantStatusTTL = 30 * time.Second

// AssistantStatus reads the lease projection and its observation time in one statement.
func (s *ChatStore) AssistantStatus(ctx context.Context, sessionID string) (activitydata.AssistantStatus, error) {
	var result activitydata.AssistantStatus
	var liveUntil, approvalUntil *time.Time
	var responding bool
	var generation int64
	var activity activitydata.AssistantActivity
	var activityTitle string
	err := s.Pool.QueryRowContext(ctx, `
		WITH clock AS MATERIALIZED (SELECT utc_now() AS observed_at), active AS MATERIALIZED (
			SELECT w.work_id, w.kind, w.status, w.phase, w.priority, w.created_at, x.lease_expires_at, x.generation, x.activity_kind, x.input_message_id,
				CASE WHEN x.activity_title_source_at=w.updated_at THEN x.activity_title END AS activity_title,
				CASE WHEN x.activity_title_source_at=w.updated_at THEN x.activity_title_at END AS activity_title_at,
				x.approval_id, x.approval_expires_at, COALESCE(x.approval_expires_at>(SELECT observed_at FROM clock) AND NOT EXISTS (
					SELECT 1 FROM work_records q WHERE q.work_id=w.work_id AND q.domain='voice_question'
				),false) AS waiting,
				(w.kind='chat' AND w.phase='model' AND COALESCE(json_array_length(w.metadata_json,'$.modelOutput.items'),0)>0 AND x.activity_kind IS NULL) AS responding,
				(w.status='running' AND w.lease_owner_id IS NOT NULL AND COALESCE(x.lease_expires_at>(SELECT observed_at FROM clock), false)) AS live
			FROM active_work_items w JOIN work_executions x USING(work_id)
			WHERE w.session_id=?1 AND NOT is_silent_work(w.kind) AND COALESCE(json_extract(w.metadata_json,'$.backgroundSilent'),0)=0 AND w.status IN ('queued','running')
		), totals AS (
			SELECT count(*) FILTER (WHERE live) AS running,
				count(*) FILTER (WHERE status='queued' AND NOT waiting) AS queued,
				count(*) FILTER (WHERE waiting) AS approvals,
				count(*) FILTER (WHERE status='running' AND NOT live AND phase IS DISTINCT FROM ?2 AND phase IS DISTINCT FROM ?3) AS recovering,
				min(lease_expires_at) FILTER (WHERE live) AS live_until,
				min(approval_expires_at) FILTER (WHERE waiting) AS approval_expires_at,
				max(lease_expires_at) FILTER (WHERE status='running' AND lease_expires_at<=(SELECT observed_at FROM clock)) AS expired_at
			FROM active
		)
		SELECT s.session_id, (SELECT observed_at FROM clock), NULLIF(max(COALESCE(latest.updated_at,''),COALESCE(totals.expired_at,''),COALESCE(focus.activity_title_at,'')),''),
			totals.running, totals.queued, totals.recovering, totals.live_until,totals.approvals,totals.approval_expires_at,
			COALESCE(focus.work_id,''), COALESCE(focus.kind,''), COALESCE(focus.responding,false),
			COALESCE(focus.generation,0), COALESCE(focus.activity_kind,''), COALESCE(focus.activity_title,''), COALESCE(focus.input_message_id,''), COALESCE(focus.approval_id,'')
		FROM active_sessions s JOIN active_session_settings settings USING(session_id)
		CROSS JOIN totals
		LEFT JOIN (
			SELECT w.updated_at FROM active_work_items w JOIN work_executions x USING(work_id)
			WHERE w.session_id=?1 AND NOT is_silent_work(w.kind) AND COALESCE(json_extract(w.metadata_json,'$.backgroundSilent'),0)=0 ORDER BY w.updated_at DESC, w.work_id DESC LIMIT 1
		) latest ON true
		LEFT JOIN (
			SELECT work_id, kind, responding, generation, activity_kind, input_message_id,
				CASE WHEN live AND NOT responding THEN activity_title END AS activity_title,
				CASE WHEN live AND NOT responding THEN activity_title_at END AS activity_title_at,
				CASE WHEN waiting THEN approval_id END AS approval_id FROM active WHERE live OR waiting
			ORDER BY live DESC, responding DESC, priority DESC, created_at, work_id LIMIT 1
		) focus ON true
		WHERE s.session_id=?1 AND s.archived_at IS NULL`, sessionID, transaction.DelegationWaitPhase, transaction.BrowserWaitPhase).Scan(
		&result.SessionID, common.TimeInto(&result.ObservedAt), common.NullableTimeInto(&result.UpdatedAt),
		&result.RunningCount, &result.QueuedCount, &result.RecoveringCount, common.NullableTimeInto(&liveUntil), &result.AwaitingApprovalCount, common.NullableTimeInto(&approvalUntil),
		&result.WorkID, &result.WorkKind, &responding, &generation, &activity, &activityTitle, &result.MessageID, &result.WaitingApprovalID,
	)
	if err != nil {
		return activitydata.AssistantStatus{}, transaction.Missing(err)
	}

	switch {
	case responding:
		result.Status, result.Label = activitydata.AssistantResponding, "正在回复"
	case result.RunningCount > 0:
		result.Status, result.Label = activitydata.AssistantWorking, activitydata.AssistantWorkingLabel
		result.ActivityDescription = activity.Description()
		if activitydata.ValidActivityTitle(activityTitle) {
			result.ActivityDescription = activityTitle
		}
		s.videoMu.Lock()
		if s.decoding[videoRun{result.WorkID, generation}] > 0 {
			result.ActivityDescription = "分析视频"
		}
		s.videoMu.Unlock()
	case result.AwaitingApprovalCount > 0:
		result.Status, result.Label = activitydata.AssistantAwaitingApproval, "等待审批"
	default:
		result.Status, result.Label = activitydata.AssistantOnline, "空闲"
	}
	result.ObservedAt = result.ObservedAt.UTC()
	result.ValidUntil = result.ObservedAt.Add(AssistantStatusTTL)
	if liveUntil != nil && liveUntil.Before(result.ValidUntil) {
		result.ValidUntil = liveUntil.UTC()
	}
	if approvalUntil != nil && approvalUntil.Before(result.ValidUntil) {
		result.ValidUntil = approvalUntil.UTC()
	}
	var updated string
	if result.UpdatedAt != nil {
		at := result.UpdatedAt.UTC()
		result.UpdatedAt = &at
		updated = at.Format(time.RFC3339Nano)
	}
	// Observing a snapshot or renewing a live lease only refreshes its validity.
	projection := fmt.Sprintf("%q %q %q %q %q %q %q %q %d %d %d %d", result.SessionID, result.Status,
		result.WorkID, result.WorkKind, result.ActivityDescription, result.MessageID, result.WaitingApprovalID, updated,
		result.RunningCount, result.QueuedCount, result.RecoveringCount, result.AwaitingApprovalCount)
	digest := sha256.Sum256([]byte(projection))
	result.Revision = hex.EncodeToString(digest[:])
	return result, nil
}

// Decoding precedes inference and may last less than one status poll. Overlay
// only the live lease, without changing the durable phase or activity title.
type videoRun struct {
	id         string
	generation int64
}

func (s *ChatStore) AnalyzingVideo(w workdata.Work) func() {
	key := videoRun{w.ID, w.Generation}
	s.videoMu.Lock()
	if s.decoding == nil {
		s.decoding = make(map[videoRun]int)
	}
	s.decoding[key]++
	s.videoMu.Unlock()
	return func() {
		s.videoMu.Lock()
		defer s.videoMu.Unlock()
		s.decoding[key]--
		if s.decoding[key] == 0 {
			delete(s.decoding, key)
		}
	}
}
