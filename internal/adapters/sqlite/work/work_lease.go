package work

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	setup "github.com/dearsprout/sprout/internal/features/setup/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
)

var claimQuery = `SELECT w.work_id,w.kind,
 COALESCE(w.metadata_json->>'model',''),COALESCE(w.metadata_json->>'quotaProvider',''),
 COALESCE(w.metadata_json->>'delegationRole',''),
 COALESCE(w.metadata_json->>'delegationContinuation',0),
 COALESCE(w.metadata_json->>'scheduled',0) OR COALESCE(w.metadata_json->>'backgroundSilent',0),
 (w.kind='research' AND NOT EXISTS(SELECT 1 FROM research_signals z WHERE z.work_id=w.work_id)) OR EXISTS(SELECT 1 FROM feed_runs f WHERE f.work_id=w.work_id AND f.trigger_kind IN ('manual','regenerate'))
 FROM active_work_items w JOIN work_executions x USING(work_id)
			WHERE (w.status='queued' OR (w.status='running' AND (x.lease_expires_at<=utc_now() OR
				(w.phase=?1 AND NOT EXISTS (
					SELECT 1 FROM active_browser_runs b WHERE b.work_id=w.work_id AND b.session_id=w.session_id
						AND b.expires_at>utc_now() AND (b.status='waiting_for_user' OR (b.status='ready' AND b.controller='user'))
				)))))
			AND (w.phase IS NOT 'schedule_recovery' OR EXISTS (
				SELECT 1 FROM ` + transaction.ScheduledRecoveryTables + `
				WHERE r.request_id=w.work_id AND r.status='queued' AND r.next_attempt_at<=utc_now()
				AND utc_now() < ` + transaction.ScheduledRecoveryDeadline + `))
			AND (x.approval_expires_at IS NULL OR x.approval_expires_at<=utc_now())
			AND (w.kind NOT IN ` + common.FeedControlledKinds + ` OR
				NOT EXISTS(SELECT 1 FROM feed_settings WHERE controls_json->'disabled'='true'))
			AND (w.kind NOT IN ` + common.SingleLaneKinds + ` OR NOT EXISTS (
				SELECT 1 FROM active_work_items active JOIN work_executions lease USING(work_id)
				WHERE active.kind IN ` + common.SingleLaneKinds + ` AND active.status='running' AND lease.lease_expires_at>utc_now()
			))
			AND (w.kind NOT IN ` + common.SingleLaneKinds + ` OR NOT EXISTS (SELECT 1 FROM proactivity_delivery_turns WHERE status IN ('pending','reviewed') AND lease_expires_at>utc_now()))
			AND (w.kind<>'chat' OR NOT EXISTS (
				SELECT 1 FROM active_work_items earlier
				WHERE earlier.agent_id=w.agent_id AND earlier.status IN ('queued','running')
				AND NOT (earlier.phase='model_paused' AND COALESCE(w.metadata_json->>'scheduled',0)=0 AND COALESCE(w.metadata_json->>'delegationContinuation',0)=0)
				AND (earlier.acceptance_seq<w.acceptance_seq OR (
					earlier.status='running' AND earlier.acceptance_seq>w.acceptance_seq
					AND EXISTS(SELECT 1 FROM voice_tasks v WHERE v.work_id=w.work_id)
					AND EXISTS(SELECT 1 FROM work_executions busy WHERE busy.work_id=earlier.work_id AND busy.lease_expires_at>utc_now())
				))
				AND NOT (earlier.status='queued' AND EXISTS (
					SELECT 1 FROM voice_tasks prev JOIN voice_tasks next ON prev.call_id=next.call_id
					JOIN active_voice_transcripts c ON c.call_id=prev.call_id
					JOIN work_executions parked ON parked.work_id=prev.work_id
					WHERE prev.work_id=earlier.work_id AND next.work_id=w.work_id AND NOT c.has_ended
					AND parked.approval_expires_at>utc_now()
				))
			))
			ORDER BY w.priority DESC,` + common.ClaimOrder + `,w.created_at,w.work_id`

func (s *WorkStore) Claim(ctx context.Context, owner string, lease time.Duration) (workdata.Work, error) {
	var item workdata.Work
	err := s.Write(ctx, func(tx *common.Tx) error {
		if s.Restarting.Load() {
			return nil
		}
		if err := transaction.ExpireFeedWireJobs(ctx, tx); err != nil {
			return err
		}
		var id string
		var background bool
		rows, err := tx.QueryContext(ctx, claimQuery, transaction.BrowserWaitPhase)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var candidate, kind, requested, paused, role string
			var publication, scheduled, manual bool
			if err := rows.Scan(&candidate, &kind, &requested, &paused, &role, &publication, &scheduled, &manual); err != nil {
				return err
			}
			policy := workdata.MetadataForWork(kind)
			if policy.Kind == "" {
				return fmt.Errorf("unknown work kind %q", kind)
			}
			kind = policy.Kind
			background = policy.BackgroundClaim(scheduled, publication, manual)
			if background && s.ModelAvailable != nil {
				if paused != "" && !s.ModelAvailable(paused) {
					continue
				}
				if scheduled && policy.Chat {
					kind = "scheduled"
				}
				if publication {
					kind = "publication"
				}
				if role != "" {
					kind = role
				}
				ref, runtime, err := common.BoundModel(ctx, tx, candidate, kind)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				if runtime != "" && runtime != "builtin" {
					ref = "@runtime:" + runtime
				} else if _, name, _ := strings.Cut(ref, "/"); runtime == "" && requested != name && strings.Contains(requested, "/") {
					ref = requested
				}
				if !s.ModelAvailable(ref) {
					// A waiting publication must not block a later user message in this mailbox.
					if publication || scheduled {
						if _, err := tx.ExecContext(ctx, "UPDATE work_items SET phase='model_paused' WHERE work_id=? AND kind='chat' AND status='queued' AND phase='admission'", candidate); err != nil {
							return err
						}
					}
					continue
				}
			}
			id = candidate
			break
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if id == "" {
			return rows.Err()
		}
		if _, err := tx.ExecContext(ctx, `UPDATE work_items SET status='running',phase='execute',metadata_json=json_remove(metadata_json,'$.modelOutput','$.quotaProvider'),
			lease_owner_id=?2,updated_at=?3 WHERE work_id=?1`, id, owner, common.TimeBind(time.Now().UTC())); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE work_executions SET generation=generation+1,
			activity_title=NULL,activity_title_source_at=NULL,activity_title_at=NULL,
			lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', (+?2/1000.0) || ' seconds') || '000000+00:00') WHERE work_id=?1`, id, lease.Milliseconds()); err != nil {
			return err
		}
		item, err = transaction.ResumeWork(ctx, tx, tx.QueryRowContext(ctx, transaction.WorkSelect+" WHERE w.work_id=?1", id))
		if err != nil {
			return err
		}
		item.Background = background
		if item.ForegroundText() && !item.Background {
			item.PendingInstalls, err = pendingInstalls(ctx, tx, item)
			if err != nil {
				return err
			}
		}
		// Resolve the bound user turn on each claim without copying a transcript
		// into the handoff, its connector follow-up or the saved checkpoint.
		if item.UsesBoundUserMessage() {
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE((
				SELECT m.body FROM work_executions x JOIN active_messages m ON m.message_id=x.input_message_id
				JOIN chat_events e USING(event_seq) JOIN active_session_events se USING(event_seq)
				WHERE x.work_id=? AND se.session_id=? AND m.role='user' AND e.visibility='visible'
			),'')`, id, item.SessionID).Scan(&item.ApprovalPurpose); err != nil {
				return err
			}
		}
		if err := transaction.QueueActivity(ctx, tx, id); err != nil {
			return err
		}
		if item.Kind == feeddata.WorkKind {
			if err := transaction.StartFeedRun(ctx, tx, id); err != nil {
				return err
			}
		}
		if item.Kind == feeddata.WireWorkKind {
			if err := transaction.StartFeedWireJob(ctx, tx, id); err != nil {
				return err
			}
		}
		if item.Scheduled {
			if err := transaction.StartScheduledRun(ctx, tx, id); err != nil {
				return err
			}
			if item.Kind == workdata.KindResearch && !item.ScheduledPublicResearch {
				var evidence []byte
				if err := tx.QueryRowContext(ctx, `SELECT (SELECT payload_json FROM work_records WHERE work_id=? AND domain='watcher_evidence')`, id).Scan(&evidence); err != nil {
					return err
				}
				item.WatcherEvidence = evidence
				if err := tx.QueryRowContext(ctx, `SELECT count(*)>0,coalesce(max(`+transaction.UserDeviceTaskOrigin+`),0)
					FROM job_runs r JOIN active_job_inputs i USING(job_id)
					WHERE r.request_id=?1 AND r.status='running' AND i.session_id=?2
					AND i.kind='followup' AND NOT i.is_public_research AND i.archived_at IS NULL AND i.status<>'cancelled'
					AND NOT EXISTS (SELECT 1 FROM active_app_followups f WHERE f.job_id=r.job_id)
				`, id, item.SessionID).Scan(&item.ScheduledFollowup, &item.UserScheduledTask); err != nil {
					return err
				}
				if len(evidence) > 0 {
					item.ScheduledFollowup = true
				}
			}
		}
		if err := transaction.LoadCommandOrigin(ctx, tx, &item); err != nil {
			return err
		}
		if item.KindPolicy().QuietEvents {
			return nil
		}
		return transaction.AppendEvent(ctx, tx, item.SessionID, id, "work.running", "", "", nil)
	})
	if err == nil && item.ID == "" {
		err = job.ErrNoWork
	}
	return item, err
}

// The session mailbox serializes chat turns. Read without consuming so a
// cancelled or failed recipient leaves the same facts for the next turn.
func pendingInstalls(ctx context.Context, tx *common.Tx, work workdata.Work) ([]setup.InstallWait, error) {
	rows, err := tx.QueryContext(ctx, `SELECT w.work_id,substr(w.metadata_json->>'connectorContinuation',?3)
		FROM active_work_items w JOIN work_executions x USING(work_id)
		JOIN active_messages source ON source.message_id=x.input_message_id
		WHERE w.session_id=?1 AND w.kind='chat' AND w.status='cancelled'
		AND w.terminalized_at>=datetime('now','-24 hours')
		AND w.metadata_json->>'pendingInstallFrom' <= (SELECT m.event_seq FROM work_executions current
			JOIN active_messages m ON m.message_id=current.input_message_id WHERE current.work_id=?2 AND m.role='user')
		ORDER BY w.terminalized_at,w.work_id`, work.SessionID, work.ID, len(setup.InstallWaitPrefix)+1)
	if err != nil {
		return nil, err
	}
	return common.CollectRows(rows, func(row common.Scanner) (setup.InstallWait, error) {
		var fact setup.InstallWait
		err := row.Scan(&fact.WorkID, common.JsonInto(&fact.Result))
		return fact, err
	})
}

func (s *WorkStore) Renew(ctx context.Context, work workdata.Work, lease time.Duration) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', (+?2/1000.0) || ' seconds') || '000000+00:00') WHERE work_id=?1`, work.ID, lease.Milliseconds())
		return err
	})
}

func (s *WorkStore) RecordWorkFailure(ctx context.Context, work workdata.Work) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE work_executions SET failed_attempt_count=failed_attempt_count+1 WHERE work_id=?1`, work.ID)
		return err
	})
}

// PauseWork preserves the log and all failure budgets. Only this lease may
// release ownership. The refusing provider may differ from the primary model.
func (s *WorkStore) PauseWork(ctx context.Context, work workdata.Work, provider string) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE work_items SET status='queued',phase='model_paused',lease_owner_id=NULL,metadata_json=json_set(metadata_json,'$.quotaProvider',?) WHERE work_id=?`, provider, work.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE work_executions SET lease_expires_at=NULL WHERE work_id=?", work.ID); err != nil {
			return err
		}
		if work.Kind == feeddata.WireWorkKind {
			_, err := tx.ExecContext(ctx, "UPDATE feed_continuation_batches SET started_at=NULL,run_expires_at=NULL WHERE work_id=?", work.ID)
			return err
		}
		return nil
	})
}

func (s *WorkStore) WorkChanges() <-chan struct{} { return s.Changes.Queue.Watch() }

func (s *WorkStore) HasPendingWork(ctx context.Context) bool {
	var pending bool
	err := s.Pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM work_items WHERE status IN ('queued','running'))
 OR EXISTS(SELECT 1 FROM feed_continuation_batches WHERE work_id IS NOT NULL AND finished_at IS NULL)`).Scan(&pending)
	return err != nil || pending
}
