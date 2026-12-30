package transaction

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	deliverydata "github.com/dearsprout/sprout/internal/features/delivery/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func Enqueue(ctx context.Context, tx *common.Tx, key, jobID, runID string, item deliverydata.Delivery, status string, now time.Time) error {
	if strings.ContainsRune(item.Text, 0) || strings.ContainsRune(item.SessionID, 0) {
		return fmt.Errorf("%w: invalid delivery content", recorderr.ErrInvalid)
	}
	raw, err := json.Marshal(item)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO deliveries(delivery_id,job_id,source_run_id,payload_json,status,next_attempt_at,created_at,updated_at)
		VALUES(?1,?2,?3,?4,?5,?6,?6,?6) ON CONFLICT DO NOTHING`, key, jobID, runID, string(raw), status, common.TimeBind(now.Truncate(time.Second)))
	return err
}

func DispatchDue(ctx context.Context, tx *common.Tx, now time.Time) error {
	const pageSize = 200
	var afterCreated time.Time
	var afterKey *string
	sent := 0
	for sent < pageSize {
		rows, err := tx.QueryContext(ctx, `SELECT d.delivery_id,d.job_id,d.payload_json,d.created_at,
			COALESCE(i.session_id,''),COALESCE(r.request_id,''),CASE WHEN i.kind='reminder' AND j.schedule_kind='once' AND r.trigger_kind='scheduled'
				AND r.request_id IS NULL AND r.scheduled_at=j.next_run_at THEN r.scheduled_at END,COALESCE(j.time_zone,'')
			FROM deliveries d
			LEFT JOIN job_runs r ON r.job_run_id=d.source_run_id AND r.job_id=d.job_id AND d.delivery_id=r.job_run_id
				AND r.trigger_kind IN ('scheduled','manual') AND r.status='succeeded'
			LEFT JOIN active_job_inputs i ON i.job_id=r.job_id AND i.archived_at IS NULL AND i.status<>'cancelled'
			LEFT JOIN jobs j ON j.job_id=i.job_id
			WHERE d.status='pending' AND d.next_attempt_at<=?1 AND (?3 IS NULL OR (d.created_at,d.delivery_id)>(?2,?3))
			ORDER BY d.created_at,d.delivery_id LIMIT ?4`, common.TimeBind(now), common.TimeBind(afterCreated), afterKey, pageSize)
		if err != nil {
			return err
		}
		batch, err := common.CollectRows(rows, func(row common.Scanner) (deliverydata.PendingDelivery, error) {
			var v deliverydata.PendingDelivery
			err := row.Scan(&v.Key, &v.JobID, &v.Raw, common.TimeInto(&afterCreated), &v.TaskSession, &v.TaskWorkID, common.NullableTimeInto(&v.ReminderDue), &v.TaskTimeZone)
			v.Created = afterCreated.Unix()
			return v, err
		})
		if err != nil {
			return err
		}
		accepted, err := DispatchDeliveries(ctx, tx, now, batch, pageSize-sent)
		if err != nil || len(batch) < pageSize {
			return err
		}
		sent += accepted
		afterKey = &batch[len(batch)-1].Key
	}
	return nil
}

func DispatchDeliveries(ctx context.Context, tx *common.Tx, now time.Time, batch []deliverydata.PendingDelivery, limit int) (int, error) {
	type ready struct {
		key, jobID, taskWorkID string
		requested              bool
		deliverydata.Delivery
	}
	deliveries := make([]ready, 0, len(batch))
	sessions := make([]string, 0, len(batch))
	for _, pending := range batch {
		item, failure := pending.Prepare(now)
		switch {
		case failure != "":
			if _, err := tx.ExecContext(ctx, `UPDATE deliveries SET status='failed',
				updated_at=?2,last_error=?3 WHERE delivery_id=?1`, pending.Key, common.TimeBind(now.Truncate(time.Second)), failure); err != nil {
				return 0, err
			}
			if err := AppendCurrentTaskUpdate(ctx, tx, pending.JobID); err != nil {
				return 0, err
			}
		case item.ExpiresAt != nil && !item.ExpiresAt.After(now):
			if _, err := tx.ExecContext(ctx, `UPDATE proactivity_opportunities SET status='expired' WHERE delivery_id=?1 AND status='pending'`, pending.Key); err != nil {
				return 0, err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE deliveries SET status='expired',updated_at=?2,
				last_error='delivery deadline passed' WHERE delivery_id=?1`, pending.Key, common.TimeBind(now.Truncate(time.Second))); err != nil {
				return 0, err
			}
			if err := AppendCurrentTaskUpdate(ctx, tx, pending.JobID); err != nil {
				return 0, err
			}
		default:
			deliveries = append(deliveries, ready{pending.Key, pending.JobID, pending.TaskWorkID, pending.TaskSession != "", item})
			sessions = append(sessions, item.SessionID)
		}
	}
	if len(deliveries) == 0 {
		return 0, nil
	}
	preferences, err := DeliverySettings(ctx, tx, sessions)
	if err != nil {
		return 0, err
	}
	sent := 0
	for _, item := range deliveries {
		current, err := validateOnboardingDelivery(ctx, tx, item.key, item.SessionID, now)
		if err != nil {
			return 0, err
		}
		if !current {
			continue
		}
		// Proactive outcomes always pass the leased final conversation turn.
		// The ordinary scheduler and connector freshness worker cannot send a
		// saved draft directly, including when no model is configured.
		if !hasDeliveryTurnProof(ctx, item.key) {
			continue
		}
		settings, ok := preferences[item.SessionID]
		if ok && !settings.Followups && !item.requested {
			continue
		}
		if !ok || deliverydata.Quiet(settings, now) {
			next := deliverydata.NextAttempt(now, item.ExpiresAt)
			if _, err := tx.ExecContext(ctx, "UPDATE deliveries SET next_attempt_at=?2 WHERE delivery_id=?1", item.key, common.TimeBind(next.Truncate(time.Second))); err != nil {
				return 0, err
			}
			continue
		}
		valid, err := validateResearchDelivery(ctx, tx, item.key, item.SessionID, now)
		if err != nil {
			return 0, err
		}
		if !valid {
			if err := AppendCurrentTaskUpdate(ctx, tx, item.jobID); err != nil {
				return 0, err
			}
			continue
		}
		valid, err = ValidateProactiveDelivery(ctx, tx, item.key, item.SessionID, now)
		if err != nil {
			return 0, err
		}
		if !valid {
			continue
		}
		if strings.HasPrefix(item.key, "onboarding:") {
			for _, text := range item.EarlierMessages {
				if err := AppendNotifiableAssistantMessage(ctx, tx, item.SessionID, "", text, nil, "", now); err != nil {
					return 0, err
				}
			}
			id, err := appendMessageWithData(ctx, tx, item.SessionID, "", chatdata.Message{Role: "assistant", Text: item.Text, CreatedAt: now, QuickReplies: item.QuickReplies})
			if err != nil {
				return 0, err
			}
			if err := NotifyAssistantMessage(ctx, tx, item.SessionID, id); err != nil {
				return 0, err
			}
		} else if err := appendDeliveryMessage(ctx, tx, item.Delivery, item.taskWorkID, now); err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE deliveries SET status='delivered',updated_at=?2,
			delivered_at=?2,attempt_count=attempt_count+1 WHERE delivery_id=?1`, item.key, common.TimeBind(now.Truncate(time.Second))); err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE proactivity_opportunities SET status='delivered',actual_delivered_text=?2,delivered_at=?3
            WHERE delivery_id=?1 AND status='pending'`, item.key, item.Text, common.TimeBind(now)); err != nil {
			return 0, err
		}
		if err := AppendCurrentTaskUpdate(ctx, tx, item.jobID); err != nil {
			return 0, err
		}
		sent++
		if sent == limit {
			break
		}
	}
	return sent, nil
}

func appendDeliveryMessage(ctx context.Context, tx *common.Tx, item deliverydata.Delivery, taskWorkID string, now time.Time) error {
	// A scheduled reply may have waited through quiet hours. Resolve the
	// originating task's alarms now, without making the delivery a chat run.
	if taskWorkID != "" {
		refs, err := alarmReferences(ctx, tx, item.SessionID, taskWorkID)
		if err != nil {
			return err
		}
		if len(refs) > 0 {
			id, err := AppendCardMessage(ctx, tx, item.SessionID, "", chatdata.Message{Role: "assistant", Text: item.Text, CreatedAt: now, Cards: refs})
			if err != nil {
				return err
			}
			return NotifyAssistantMessage(ctx, tx, item.SessionID, id)
		}
	}
	return AppendNotifiableAssistantMessage(ctx, tx, item.SessionID, "", item.Text, nil, "", now)
}

func DeliverySettings(ctx context.Context, tx *common.Tx, sessionIDs []string) (map[string]workdata.Settings, error) {
	rows, err := tx.QueryContext(ctx, `SELECT session_id,settings_json FROM active_session_settings JOIN active_sessions USING(session_id)
		WHERE session_id IN (SELECT value FROM json_each(?1)) AND archived_at IS NULL`, common.JsonArray(sessionIDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	settings := make(map[string]workdata.Settings, len(sessionIDs))
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		prefs := &workdata.Settings{Followups: true}
		if json.Unmarshal(raw, &prefs) == nil && prefs != nil {
			settings[id] = *prefs
		}
	}
	return settings, rows.Err()
}
