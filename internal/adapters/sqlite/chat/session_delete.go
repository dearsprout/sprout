package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *ChatStore) DeleteSession(ctx context.Context, id string) error {
	stopped := false
	err := s.Write(ctx, func(tx *common.Tx) error {
		session, err := transaction.ScanSession(tx.QueryRowContext(ctx, transaction.SessionByID, id))
		if errors.Is(err, sql.ErrNoRows) {
			deleted, err := transaction.SessionIsDeleted(ctx, tx, id)
			if err != nil || deleted {
				return err
			}
			return recorderr.ErrNotFound
		}
		if err != nil {
			return err
		}
		if session.IsPrimary {
			return chatdata.ErrPrimarySessionProtected
		}
		if session.Kind != chatdata.SessionSideChat && session.Kind != chatdata.SessionApp {
			return recorderr.ErrNotFound
		}
		if err := stopSession(ctx, tx, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET deleted_at=utc_now() WHERE session_id=?`, id); err != nil {
			return err
		}
		if session.Kind == chatdata.SessionApp {
			tx.AppChanged(id, true)
		}
		stopped = true
		return transaction.AppendSessionEvent(ctx, tx, session, "deleted")
	})
	if err == nil && stopped && s.SessionStopped != nil {
		s.SessionStopped(id)
	}
	return err
}

// Invalidate leases and pending sends before hiding the owner. A worker
// finishing after commit cannot publish through the old lease.
func stopSession(ctx context.Context, tx *common.Tx, id string) error {
	tx.StopWatchers(id, "")
	rows, err := tx.QueryContext(ctx, `SELECT work_id FROM work_items WHERE status IN ('queued','running') AND
 (session_id=?1 OR work_id IN (SELECT work_id FROM app_tasks WHERE app_id=?1)
 OR work_id IN (SELECT r.request_id FROM job_runs r JOIN app_followups f USING(job_id) WHERE f.app_id=?1))`, id)
	if err != nil {
		return err
	}
	ids, err := common.CollectRows(rows, common.ScanScalar[string])
	if err != nil {
		return err
	}
	for _, work := range ids {
		if err := transaction.CancelSessionWork(ctx, tx, work); err != nil {
			return err
		}
	}
	const jobs = `(SELECT job_id FROM job_inputs WHERE session_id=?1 UNION SELECT job_id FROM app_followups WHERE app_id=?1)`
	if err := execSessionDeletes(ctx, tx, id,
		// Drop live control capabilities and transient process output. Retain
		// the delivery digest for late, idempotent host acknowledgements.
		`DELETE FROM process_controls WHERE session_id=?1`,
		`UPDATE process_receipts SET work_id=NULL,status='discarded',completion_json=NULL,tool_reply_json=NULL,model_reply_json=NULL,model_reply_version=NULL,
 settled_at=coalesce(settled_at,utc_now()),stop_reason=coalesce(stop_reason,'owner_deleted'),stop_requested_at=coalesce(stop_requested_at,utc_now()) WHERE session_id=?1`,
		`UPDATE approvals SET status='revoked',revision=revision+1,updated_at=utc_now() WHERE session_id=?1 AND status IN ('pending','approved')`,
		`UPDATE browser_runs SET status='closed',controller='none',revision=revision+1,updated_at=utc_now() WHERE session_id=?1 AND controller<>'none'`,
		`DELETE FROM browser_grants WHERE session_id=?1`,
		`DELETE FROM browser_task_grants WHERE session_id=?1`,
		`UPDATE watchers SET is_enabled=0,next_run_at=NULL,revision=revision+1 WHERE session_id=?1`,
		`UPDATE jobs SET is_enabled=0,updated_at=utc_now() WHERE job_id IN `+jobs,
		`UPDATE deliveries SET status='cancelled',updated_at=utc_now() WHERE status='pending' AND
 (job_id IN `+jobs+` OR CASE WHEN json_valid(payload_json) THEN payload_json->>'sessionId' END=?1)`,
		`UPDATE job_inputs SET status='cancelled' WHERE job_id IN `+jobs+` AND status IN ('scheduled','paused')`,
		`UPDATE app_tasks SET is_retired=1 WHERE app_id=?1`,
		`UPDATE app_schedule_runs SET status='failed',error_code='deleted',finished_at=utc_now(),lease_expires_at=NULL WHERE app_id=?1 AND status='running'`,
		`UPDATE app_schedules SET status='deleted',next_run_at=NULL WHERE app_id=?1 AND status IN ('active','paused')`,
		`UPDATE ios_notifications SET status='suppressed',lease_expires_at=NULL WHERE session_id=?1 AND status IN ('pending','sending')`,
		`UPDATE web_push_deliveries SET is_finished=1,lease_expires_at=NULL WHERE session_id=?1 AND NOT is_finished`,
		`UPDATE voice_incoming_calls SET status='cancelled',ended_at=utc_now() WHERE session_id=?1 AND status='ringing'`,
		`UPDATE voice_transcripts SET has_ended=1 WHERE session_id=?1`,
		`UPDATE alarm_commands SET status='cancelled' WHERE session_id=?1 AND status IN ('submitted','received','awaitingAuthorization')`,
	); err != nil {
		return err
	}
	primary, err := common.ScanScalar[string](tx.QueryRowContext(ctx, "SELECT coalesce((SELECT session_id FROM active_session_settings WHERE is_primary),'')"))
	if err != nil || primary == "" {
		return err
	}
	rows, err = tx.QueryContext(ctx, "SELECT watcher_id FROM watchers WHERE session_id=?", id)
	if err != nil {
		return err
	}
	ids, err = common.CollectRows(rows, common.ScanScalar[string])
	if err != nil {
		return err
	}
	for _, watcher := range ids {
		if err := transaction.WatcherChanged(ctx, tx, primary, watcher); err != nil {
			return err
		}
	}
	return nil
}

func purgeSessionJobs(ctx context.Context, tx *common.Tx, jobs []string) error {
	if len(jobs) == 0 {
		return nil
	}
	return execSessionDeletes(ctx, tx, jobs,
		`DELETE FROM deliveries WHERE job_id IN (SELECT value FROM json_each(?1))`,
		`DELETE FROM job_runs WHERE job_id IN (SELECT value FROM json_each(?1))`,
		`DELETE FROM job_inputs WHERE job_id IN (SELECT value FROM json_each(?1))`,
		`DELETE FROM jobs WHERE job_id IN (SELECT value FROM json_each(?1))`,
	)
}

// PurgeSession is reserved for removing private mailbox data.
func PurgeSession(ctx context.Context, tx *common.Tx, id string) error {
	tx.StopWatchers(id, "")
	if err := tx.ReleaseFiles(ctx, id, ""); err != nil {
		return err
	}
	var jobs, works, agents, watchers []string
	var events []int64
	var shared bool
	err := tx.QueryRowContext(ctx, `WITH work AS (
			SELECT work_id FROM work_items WHERE session_id=?1
		), owned_agents AS (
			SELECT agent_id FROM agents WHERE session_id=?1
		), owned_events AS (
			SELECT event_seq FROM session_events WHERE session_id=?1
			UNION SELECT event_seq FROM chat_events WHERE agent_id IN (SELECT agent_id FROM owned_agents)
				OR request_id IN (SELECT work_id FROM work)
		)
		SELECT (SELECT json_group_array(job_id) FROM job_inputs WHERE session_id=?1),
 (SELECT json_group_array(watcher_id) FROM watchers WHERE session_id=?1),
			(SELECT json_group_array(work_id) FROM work),
			(SELECT json_group_array(agent_id) FROM owned_agents), (SELECT json_group_array(event_seq) FROM owned_events),
			EXISTS(SELECT 1 FROM session_events WHERE session_id<>?1 AND event_seq IN (SELECT event_seq FROM owned_events))`,
		id).Scan(common.JsonInto(&jobs), common.JsonInto(&watchers), common.JsonInto(&works), common.JsonInto(&agents), common.JsonInto(&events), &shared)
	if err != nil {
		return err
	}
	if shared {
		return fmt.Errorf("%w，其他会话正在共享这里的消息事件，请先解除共享。", chatdata.ErrSessionDependency)
	}
	if err := purgeSessionsDeliveries(ctx, tx, id); err != nil {
		return err
	}
	if err := purgeSessionJobs(ctx, tx, jobs); err != nil {
		return err
	}
	if err := execSessionDeletes(ctx, tx, id,
		`DELETE FROM quick_replies WHERE session_id=?1`,
		`DELETE FROM message_reactions WHERE session_id=?1`,
		`DELETE FROM message_artifacts WHERE session_id=?1`,
		`DELETE FROM message_parts WHERE session_id=?1`,
		`DELETE FROM browser_runs WHERE session_id=?1`,
		`DELETE FROM artifact_writes WHERE session_id=?1`,
		`DELETE FROM artifacts WHERE session_id=?1`,
		`DELETE FROM goal_entries WHERE session_id=?1`,
		`DELETE FROM goals WHERE session_id=?1`,
		`DELETE FROM session_resources WHERE session_id=?1`,
		`DELETE FROM session_signals WHERE session_id=?1`,
		`DELETE FROM session_events WHERE session_id=?1`,
		`DELETE FROM session_inventory_events WHERE session_id=?1`,
	); err != nil {
		return err
	}
	if err := execSessionDeletes(ctx, tx, agents,
		`DELETE FROM context_items WHERE agent_id IN (SELECT value FROM json_each(?1))`,
		`DELETE FROM restart_checkpoints WHERE agent_id IN (SELECT value FROM json_each(?1))`,
	); err != nil {
		return err
	}
	if err := execSessionDeletes(ctx, tx, works,
		`UPDATE process_receipts SET status='discarded',completion_json=NULL,tool_reply_json=NULL,model_reply_json=NULL,model_reply_version=NULL,settled_at=COALESCE(settled_at,utc_now()),stop_reason=COALESCE(stop_reason,'owner_deleted'),stop_requested_at=COALESCE(stop_requested_at,utc_now()) WHERE work_id IN (SELECT value FROM json_each(?1))`,
		`DELETE FROM research_signals WHERE work_id IN (SELECT value FROM json_each(?1))`,
		`DELETE FROM work_executions WHERE work_id IN (SELECT value FROM json_each(?1))`,
	); err != nil {
		return err
	}
	if err := execSessionDeletes(ctx, tx, events,
		`DELETE FROM tool_calls WHERE event_seq IN (SELECT value FROM json_each(?1))`,
		`DELETE FROM tool_outputs WHERE event_seq IN (SELECT value FROM json_each(?1))`,
		`DELETE FROM messages WHERE event_seq IN (SELECT value FROM json_each(?1))`,
		`DELETE FROM chat_events WHERE event_seq IN (SELECT value FROM json_each(?1))`,
	); err != nil {
		return err
	}
	if err := execSessionDeletes(ctx, tx, id,
		`DELETE FROM session_settings WHERE session_id=?1`,
		`DELETE FROM sessions WHERE session_id=?1`,
	); err != nil {
		return err
	}
	// Deleting the session also erases its event history. Keep only the
	// invalidation IDs on the primary stream so open directories refresh.
	if len(watchers) > 0 {
		primary, err := common.ScanScalar[string](tx.QueryRowContext(ctx, "SELECT coalesce((SELECT session_id FROM session_settings WHERE is_primary),'')"))
		if err != nil {
			return err
		}
		if primary != "" {
			for _, watcher := range watchers {
				if err := transaction.WatcherChanged(ctx, tx, primary, watcher); err != nil {
					return err
				}
			}
		}
	}
	if err := execSessionDeletes(ctx, tx, works,
		`UPDATE job_runs SET request_id=NULL WHERE request_id IN (SELECT value FROM json_each(?1))`,
		`DELETE FROM work_items WHERE work_id IN (SELECT value FROM json_each(?1))`,
	); err != nil {
		return err
	}
	return execSessionDeletes(ctx, tx, agents, `DELETE FROM agents WHERE agent_id IN (SELECT value FROM json_each(?1))`)
}

// Onboarding, watchers and proactive messages can enqueue without a scheduled job.
// Match their payload sessionId exactly and skip malformed unrelated payloads.
func purgeSessionsDeliveries(ctx context.Context, tx *common.Tx, sessionID string) error {
	rows, err := tx.QueryContext(ctx, `SELECT o.delivery_id,o.payload_json FROM deliveries o
		WHERE NOT EXISTS (SELECT 1 FROM job_inputs i WHERE i.job_id=o.job_id)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	keys := []string{}
	for rows.Next() {
		var key string
		var payload []byte
		if err := rows.Scan(&key, &payload); err != nil {
			return err
		}
		var fields map[string]json.RawMessage
		var owner string
		if json.Unmarshal(payload, &fields) == nil && json.Unmarshal(fields["sessionId"], &owner) == nil && owner == sessionID {
			keys = append(keys, key)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return execSessionDeletes(ctx, tx, keys, `DELETE FROM deliveries WHERE delivery_id IN (SELECT value FROM json_each(?1))`)
}

func execSessionDeletes(ctx context.Context, tx *common.Tx, arg any, queries ...string) error {
	switch v := arg.(type) {
	case []string:
		arg = common.JsonArray(v)
	case []int64:
		arg = common.JsonArray(v)
	}
	for _, query := range queries {
		if _, err := tx.ExecContext(ctx, query, arg); err != nil {
			return err
		}
	}
	return nil
}
