package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	deliverydata "github.com/dearsprout/sprout/internal/features/delivery/contract"
	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *ChatStore) Settings(ctx context.Context, sessionID string) (workdata.Settings, error) {
	var settings workdata.Settings
	var raw []byte
	err := s.Pool.QueryRowContext(ctx, "SELECT settings_json FROM active_session_settings WHERE session_id=?1", sessionID).Scan(&raw)
	if err != nil {
		return settings, transaction.Missing(err)
	}
	if err := json.Unmarshal(raw, &settings); err != nil {
		return settings, err
	}
	if settings.TimeZone == "" {
		settings.TimeZone = "UTC"
	}
	return settings, nil
}

func (s *ChatStore) SetSettings(ctx context.Context, sessionID string, settings workdata.Settings) error {
	if settings.TimeZone == "" {
		settings.TimeZone = "UTC"
	}
	settings.Guidance = strings.TrimSpace(settings.Guidance)
	if !settings.ValidGuidance() {
		return fmt.Errorf("%w: invalid follow-up guidance", recorderr.ErrInvalid)
	}
	if _, err := time.LoadLocation(settings.TimeZone); err != nil {
		return fmt.Errorf("%w: unknown quiet-hours time zone", recorderr.ErrInvalid)
	}
	if (settings.QuietFrom == "") != (settings.QuietTo == "") {
		return fmt.Errorf("%w: quiet hours require a start and an end", recorderr.ErrInvalid)
	}
	for _, value := range []string{settings.QuietFrom, settings.QuietTo} {
		if value == "" {
			continue
		}
		if v, err := time.Parse("15:04", value); err != nil || v.Format("15:04") != value {
			return fmt.Errorf("%w: quiet hours require HH:MM", recorderr.ErrInvalid)
		}
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		if !settings.Followups {
			primary, err := common.ScanScalar[bool](tx.QueryRowContext(ctx, "SELECT is_primary FROM active_session_settings WHERE session_id=?", sessionID))
			if err != nil {
				return transaction.Missing(err)
			}
			if primary {
				tx.StopWatchers("", "")
			}
		}
		tag, err := tx.ExecContext(ctx, `UPDATE session_settings SET settings_json=?2 WHERE session_id=?1`, sessionID, string(raw))
		if err != nil {
			return err
		}
		if common.Affected(tag) == 0 {
			return recorderr.ErrNotFound
		}
		return nil
	})
}

func (s *ChatStore) Signal(ctx context.Context, signal workdata.Signal) error {
	if strings.TrimSpace(signal.ID) == "" || strings.TrimSpace(signal.Text) == "" || strings.ContainsRune(signal.Text, 0) {
		return fmt.Errorf("%w: event requires a stable ID and text", recorderr.ErrInvalid)
	}
	if signal.ExpiresAt != nil {
		expiry := signal.ExpiresAt.UTC()
		if expiry.Year() < 1 || expiry.Year() > 9999 {
			return fmt.Errorf("%w: event expiry must be a valid UTC date", recorderr.ErrInvalid)
		}
		signal.ExpiresAt = &expiry
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		if err := transaction.RequireOpenSession(ctx, tx, signal.SessionID); err != nil {
			return err
		}
		tag, err := tx.ExecContext(ctx, `INSERT INTO session_signals(signal_id,session_id) VALUES(?1,?2) ON CONFLICT DO NOTHING`, signal.ID, signal.SessionID)
		if err != nil || common.Affected(tag) == 0 {
			return err
		}
		now := time.Now()
		if signal.Research {
			if signal.ExpiresAt != nil && !signal.ExpiresAt.After(now) {
				return nil
			}
			var work workdata.Work
			if err := transaction.Submit(ctx, tx, workdata.Submission{
				ID: recorderr.NewID(), SessionID: signal.SessionID, Kind: workdata.KindResearch, Text: signal.Text,
			}, &work); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "INSERT INTO research_signals(work_id,expires_at) VALUES (?1,?2)", work.ID, common.TimeBind(signal.ExpiresAt))
			return err
		}
		runID := "event:" + signal.SessionID + ":" + signal.ID
		item := deliverydata.Delivery{SessionID: signal.SessionID, Text: signal.Text, ExpiresAt: signal.ExpiresAt}
		if err := transaction.Enqueue(ctx, tx, runID, "", runID, item, "pending", now); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, watcherDetail+`WHERE w.session_id=? AND w.trigger_kind='event' AND w.is_enabled`, signal.SessionID)
		if err != nil {
			return err
		}
		watchers, err := common.CollectRows(rows, func(row common.Scanner) (data.Watcher, error) { return scanWatcher(row, true) })
		if err != nil {
			return err
		}
		for _, rule := range watchers {
			if rule.Notification == "" || !rule.Matches(signal.Text) {
				continue
			}
			item.Text = rule.Notification
			if err := transaction.Enqueue(ctx, tx, runID+":watcher:"+rule.ID, "", runID, item, "pending", now); err != nil {
				return err
			}
			if err := transaction.RecordWatcherRun(ctx, tx, rule.ID, data.WatcherRun{StartedAt: now, Trigger: "event", Status: "matched"}); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE watchers SET last_status='matched',last_run_at=?,revision=revision+1 WHERE watcher_id=?", common.TimeBind(now), rule.ID); err != nil {
				return err
			}
			if err := transaction.WatcherChanged(ctx, tx, rule.SessionID, rule.ID); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *ChatStore) SaveResource(ctx context.Context, sessionID string, resource workdata.Resource) error {
	if resource.Kind == "hook" || resource.Kind == "watcher" {
		return recorderr.ErrInvalid
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO session_resources(session_id,kind,resource_id,data_json) VALUES(?1,?2,?3,?4)
		ON CONFLICT(session_id,kind,resource_id) DO UPDATE SET data_json=excluded.data_json`, sessionID, resource.Kind, resource.ID, common.JsonBind(resource.Data))
		return err
	})
}

func resources(ctx context.Context, db common.Queryer, sessionID, kind string) ([]workdata.Resource, error) {
	rows, err := db.QueryContext(ctx, `SELECT resource_id,data_json FROM active_session_resources WHERE session_id=?1 AND kind=?2 ORDER BY resource_id`, sessionID, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []workdata.Resource{}
	for rows.Next() {
		resource := workdata.Resource{Kind: kind}
		if err := rows.Scan(&resource.ID, common.JsonInto(&resource.Data)); err != nil {
			return nil, err
		}
		out = append(out, resource)
	}
	return out, rows.Err()
}

func (s *ChatStore) Resources(ctx context.Context, sessionID, kind string) ([]workdata.Resource, error) {
	return resources(ctx, s.Pool, sessionID, kind)
}

func (s *ChatStore) DeleteResource(ctx context.Context, sessionID, kind, id string) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		tag, err := tx.ExecContext(ctx, "DELETE FROM session_resources WHERE session_id=?1 AND kind=?2 AND resource_id=?3", sessionID, kind, id)
		if err == nil && common.Affected(tag) == 0 {
			return recorderr.ErrNotFound
		}
		return err
	})
}

// FinishResearch records the decision and applies the latest delivery preference
// in the same transaction as finalizing the research work.
func (s *ChatStore) FinishResearch(ctx context.Context, work workdata.Work, text, reason string) error {
	if strings.ContainsRune(text, 0) || strings.ContainsRune(reason, 0) {
		return fmt.Errorf("%w: invalid research result", recorderr.ErrInvalid)
	}
	if work.ConnectorFollowup() {
		var err error
		ctx, err = transaction.FreshScheduledReads(ctx, s.DB, work)
		if err != nil {
			return err
		}
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		agent, err := transaction.AssertLease(ctx, tx, work)
		if err != nil {
			return err
		}
		jobID, runID, key := "", work.ID, "research:"+work.ID
		followups := true
		if len(work.WatcherEvidence) > 0 {
			key = "watcher:" + work.ID
		} else if work.Scheduled {
			jobID, runID, err = transaction.ScheduledDelivery(ctx, tx, work)
			if err != nil {
				return err
			}
			key = runID
			text, err = transaction.IncomingFallback(ctx, tx, work, text)
			if err != nil {
				return err
			}
		} else {
			var raw []byte
			if err := tx.QueryRowContext(ctx, "SELECT settings_json FROM active_session_settings WHERE session_id=?1", work.SessionID).Scan(&raw); err != nil {
				return err
			}
			var settings workdata.Settings
			if err := json.Unmarshal(raw, &settings); err != nil {
				return err
			}
			followups = settings.Followups
		}
		var expires *time.Time
		if err := tx.QueryRowContext(ctx, `SELECT (SELECT expires_at FROM research_signals WHERE work_id=?1)`, work.ID).Scan(common.NullableTimeInto(&expires)); err != nil {
			return err
		}
		current, signature, err := transaction.ResearchContextCurrent(ctx, tx, work)
		if err != nil {
			return err
		}
		allowed := followups && strings.TrimSpace(text) != "" && current
		if !current {
			reason = "context changed before research completion"
			if work.Scheduled {
				if err := transaction.Terminalize(ctx, tx, work.ID, agent, "failed", "", reason); err != nil {
					return err
				}
				return transaction.AppendEvent(ctx, tx, work.SessionID, work.ID, "work.failed", reason, "", nil)
			}
		}

		now := time.Now()
		if expires != nil && !expires.After(now) {
			allowed = false
			reason = "research signal expired"
		}
		if allowed {
			if err := transaction.Enqueue(ctx, tx, key, jobID, runID, deliverydata.Delivery{SessionID: work.SessionID, Text: text, ExpiresAt: expires}, "pending", now); err != nil {
				return err
			}
			if signature != "" {
				if _, err := tx.ExecContext(ctx, `INSERT INTO research_delivery_contexts(delivery_id,session_id,verification_key)
                    VALUES(?1,?2,?3) ON CONFLICT DO NOTHING`, key, work.SessionID, signature); err != nil {
					return err
				}
			}
		} else if !followups {
			reason = "follow-up paused"
		}
		if err := transaction.Terminalize(ctx, tx, work.ID, agent, "completed", reason, ""); err != nil {
			return err
		}
		return transaction.AppendEvent(ctx, tx, work.SessionID, work.ID, "work.completed", "", "", nil)
	})
}
