package work

import (
	"context"
	"strings"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *WorkStore) Finish(ctx context.Context, work workdata.Work, result, failure string) error {
	return s.finish(ctx, work, result, failure, nil)
}

func (s *WorkStore) FinishWithQuickReplies(ctx context.Context, work workdata.Work, result string, options []chatdata.QuickReplyOption) error {
	return s.finish(ctx, work, result, "", options)
}

func (s *WorkStore) finish(ctx context.Context, work workdata.Work, result, failure string, options []chatdata.QuickReplyOption) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		agent, err := transaction.AssertLease(ctx, tx, work)
		if err != nil {
			return err
		}
		if failure == "" {
			if err := transaction.CheckProcessFinish(ctx, tx, work); err != nil {
				return err
			}
		}
		status := "completed"
		if failure != "" {
			status = "failed"
		}
		// A correction committed just before settlement supersedes audit failures too.
		auditFailure := work.DelegationRole == workdata.DelegationAppBuilder &&
			(failure == appsdata.RepeatedAuditReason || failure == appsdata.ReviewIncompleteReason || failure == appsdata.ReviewRejectedReason)
		if (failure == "" || work.DelegationRole == workdata.DelegationBrowser || auditFailure) && !work.Scheduled && work.KindPolicy().Conversational {
			var inputSequence int64
			if err := tx.QueryRowContext(ctx, "SELECT COALESCE((checkpoint_json->>'workInputSeq'),0) FROM work_executions WHERE work_id=?1", work.ID).
				Scan(&inputSequence); err != nil {
				return err
			}
			if err := transaction.CheckWorkInputSequence(ctx, tx, work, inputSequence); err != nil {
				return err
			}
		}
		if work.CanCoordinate() && status == "completed" {
			var unsettled bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM active_work_items w WHERE `+transaction.UnsettledDelegatedChildren+`)`,
				work.SessionID, work.ID).Scan(&unsettled); err != nil {
				return err
			}
			if unsettled {
				return recorderr.ErrConflict
			}
		}
		if work.AvatarOutcome != "" {
			current, err := transaction.AvatarPublicationCurrent(ctx, tx, work)
			if err != nil {
				return err
			}
			if !current {
				status, result, failure = "cancelled", "", ""
			}
		}
		if work.InteractiveChat() {
			result, err = transaction.IncomingFallback(ctx, tx, work, result)
			if err != nil {
				return err
			}
		}
		if err := transaction.Terminalize(ctx, tx, work.ID, agent, status, result, failure); err != nil {
			return err
		}
		if status == "completed" && work.InteractiveChat() && work.ConnectorContinuation == "" {
			// Acknowledge exactly the facts read under this lease, atomically with the reply.
			for _, fact := range work.PendingInstalls {
				if _, err := tx.ExecContext(ctx, `UPDATE work_items SET metadata_json=json_remove(metadata_json,'$.pendingInstallFrom')
					WHERE session_id=? AND work_id=? AND status='cancelled'`, work.SessionID, fact.WorkID); err != nil {
					return err
				}
			}
			if err := transaction.CompleteOnboarding(ctx, tx, work.SessionID); err != nil {
				return err
			}
		}
		if work.InteractiveChat() || work.DelegationRole == workdata.DelegationBrowser {
			needsInput := work.DelegationRole == workdata.DelegationBrowser && strings.HasPrefix(failure, "browser_report_needs_input")
			if err := transaction.FinishBrowserWork(ctx, tx, work, needsInput); err != nil {
				return err
			}
		}
		if (work.CanCoordinate() || work.KindPolicy().FeedProduction) && status == "failed" {
			if err := transaction.CancelUnsettledDelegations(ctx, tx, work.SessionID, work.ID); err != nil {
				return err
			}
		}
		if work.Kind == feeddata.WireWorkKind {
			return transaction.FinishFeedWireJob(ctx, tx, work.ID, status, result)
		}
		if work.Kind == goalsdata.BookkeepingKind {
			// Back off from settlement, not admission: a failed worker may
			// have held the lease longer than the first retry interval.
			var previous int
			if err := tx.QueryRowContext(ctx, "SELECT backoff_seconds FROM goal_review_cursors WHERE session_id=?", work.SessionID).Scan(&previous); err != nil {
				return err
			}
			seconds := tx.Rules.Goals.Delay(previous, status == "failed")
			_, err := tx.ExecContext(ctx, `UPDATE goal_review_cursors SET checked_at=utc_now(),backoff_seconds=?2 WHERE session_id=?1`, work.SessionID, seconds)
			return err
		}
		if work.Kind == workdata.KindMailbox {
			return transaction.MailboxFailure(ctx, tx, work.ID)
		}
		if work.KindPolicy().QuietEvents {
			return nil
		}
		if work.Kind == feeddata.WorkKind {
			if err := transaction.FinishFeedRun(ctx, tx, work.ID, status, result); err != nil {
				return err
			}
		} else if work.DelegationRecipientID == "" && (strings.TrimSpace(result) != "" || status == "completed" && (work.InteractiveChat() || work.DelegationContinuation && work.PublishArtifacts && !work.BackgroundSilent)) {
			if err := transaction.FinishMessage(ctx, tx, work, result, options); err != nil {
				return err
			}
		}
		if work.DelegationRecipientID != "" {
			failure = ""
		}
		if err := transaction.AppendEvent(ctx, tx, work.SessionID, work.ID, "work."+status, failure, "", nil); err != nil {
			return err
		}
		if work.DelegationRecipientID != "" {
			return transaction.NotifyDelegationRecipient(ctx, tx, work.SessionID, work.DelegationRecipientID)
		}
		if work.KindPolicy().Chat && !work.Scheduled && !work.DelegationContinuation && status == "completed" {
			if err := transaction.QueueAvatarPublication(ctx, tx, work.ID); err != nil {
				return err
			}
			return transaction.QueueDelegationContinuation(ctx, tx, work.SessionID, work.ID)
		}
		return nil
	})
}

// An empty model response is valid only after a real delivery or a pending
// workspace file. A private generation alone is not a response.
func (s *WorkStore) HasArtifactReply(ctx context.Context, work workdata.Work) (bool, error) {
	id, _, err := transaction.LastArtifactMessage(ctx, s.Pool, work.SessionID, work.ID)
	if err != nil || id != "" {
		return id != "", err
	}
	var pending bool
	err = s.Pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM artifact_writes w
		JOIN active_artifacts a USING(session_id,artifact_id)
		WHERE w.session_id=? AND w.work_id=? AND a.content_sha256 IS NULL AND a.deleted_at IS NULL)`, work.SessionID, work.ID).Scan(&pending)
	return pending, err
}
