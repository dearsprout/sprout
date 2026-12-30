package feed

import (
	"context"
	"database/sql"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"time"
)

func readFeedControls(ctx context.Context, tx *common.Tx) (feeddata.SystemControls, error) {
	var controls feeddata.SystemControls
	err := tx.QueryRowContext(ctx, `SELECT controls_json FROM feed_settings WHERE singleton`).Scan(common.JsonInto(&controls))
	return controls, err
}

func allowFeedGeneration(ctx context.Context, tx *common.Tx) error {
	controls, err := readFeedControls(ctx, tx)
	if err != nil {
		return err
	}
	if controls.Disabled {
		return feeddata.ErrGenerationPaused
	}
	return nil
}

func (s *FeedStore) FeedSystemState(ctx context.Context) (feeddata.SystemConfiguration, int64, error) {
	var state feeddata.SystemConfiguration
	var revision int64
	err := s.Transaction(ctx, &sql.TxOptions{ReadOnly: true}, func(tx *common.Tx) error {
		schedule, err := transaction.ReadFeedSchedule(tx.QueryRowContext(ctx, transaction.FeedScheduleQuery))
		if err != nil {
			return err
		}
		controls, err := readFeedControls(ctx, tx)
		state = feeddata.SystemConfiguration{Policy: schedule.Policy, Anchor: schedule.Time, Controls: &controls}
		revision = schedule.Revision
		return err
	})
	return state, revision, err
}

func (s *FeedStore) ConfigureFeedSystem(ctx context.Context, config feeddata.SystemConfiguration) error {
	return s.PublishFeedSystem(ctx, config, 0, nil)
}

// A live edit updates the schedule and publishes the prepared configuration
// under the same writer lock. A failed rename rolls the schedule back.
func (s *FeedStore) PublishFeedSystem(ctx context.Context, config feeddata.SystemConfiguration, revision int64, publish func() error) error {
	config = config.WithDefaults()
	if err := config.Validate(); err != nil {
		return err
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		if config.Controls != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE feed_settings SET controls_json=?1 WHERE singleton`, common.JsonBind(config.Controls)); err != nil {
				return err
			}
		}
		current, err := transaction.ReadFeedSchedule(tx.QueryRowContext(ctx, transaction.FeedScheduleQuery))
		if err != nil {
			return err
		}
		if publish != nil && revision != current.Revision {
			return recorderr.ErrConflict
		}
		next := current
		if config.Policy != "" {
			next.Policy = config.Policy
		}
		if config.Anchor != "" {
			next.Time = config.Anchor
		}
		if next.Policy == feeddata.ScheduleSystem {
			next.Enabled = true
			userZone, err := transaction.ReadUserTimeZone(tx.QueryRowContext(ctx, transaction.UserTimeZoneQuery))
			if err != nil {
				return err
			}
			next.TimeZone = userZone.TimeZone
		}
		if current != next {
			_, err = transaction.WriteFeedSchedule(ctx, tx, next)
		}
		if err == nil && publish != nil {
			return publish()
		}
		return err
	})
}

func readSystemSignals(ctx context.Context, tx *common.Tx, at time.Time) (feeddata.SystemSignals, error) {
	var signals feeddata.SystemSignals
	err := tx.QueryRowContext(ctx, `WITH own AS (`+transaction.FeedPrimaryQuery+`), visible_messages AS (
		SELECT m.created_at FROM own JOIN active_session_events s USING(session_id)
		JOIN active_messages m USING(event_seq) JOIN chat_events r USING(event_seq)
		WHERE m.role='user' AND r.visibility='visible' AND m.created_at BETWEEN (strftime('%Y-%m-%d %H:%M:%f', ?1, '-5 days') || '000000+00:00') AND ?1
	), visits AS (
		SELECT visited_at AS observed FROM feed_visits WHERE visited_at BETWEEN (strftime('%Y-%m-%d %H:%M:%f', ?1, '-7 days') || '000000+00:00') AND ?1
		UNION ALL SELECT seen_at FROM feed_post_reads WHERE seen_at BETWEEN (strftime('%Y-%m-%d %H:%M:%f', ?1, '-7 days') || '000000+00:00') AND ?1
	), feedback AS (
		SELECT created_at FROM feed_events WHERE created_at BETWEEN (strftime('%Y-%m-%d %H:%M:%f', ?1, '-7 days') || '000000+00:00') AND ?1
			AND (kind='reaction_changed' AND reaction IS NOT NULL OR kind IN ('discussion_recorded','share_recorded'))
	)
	SELECT EXISTS(SELECT 1 FROM active_feed_posts WHERE origin='generated'),
	       EXISTS(SELECT 1 FROM visible_messages WHERE created_at>=(strftime('%Y-%m-%d %H:%M:%f', ?1, '-72 hours') || '000000+00:00')),
	       EXISTS(SELECT 1 FROM visible_messages),
	       EXISTS(SELECT 1 FROM visits WHERE observed>=(strftime('%Y-%m-%d %H:%M:%f', ?1, '-48 hours') || '000000+00:00')),
	       EXISTS(SELECT 1 FROM feedback WHERE created_at>=(strftime('%Y-%m-%d %H:%M:%f', ?1, '-5 days') || '000000+00:00')),
	       EXISTS(SELECT 1 FROM visits UNION ALL SELECT 1 FROM feedback),
	       EXISTS(SELECT 1 FROM active_goals g JOIN own USING(session_id) WHERE g.status='active'),
	       EXISTS(SELECT 1 FROM active_work_items w JOIN work_executions x USING(work_id) JOIN own USING(session_id)
	       WHERE w.kind='chat' AND w.status='running' AND x.lease_expires_at>?1)`, common.TimeBind(at)).
		Scan(&signals.HasPost, &signals.Main72h, &signals.Main5d, &signals.Read48h,
			&signals.Engaged5d, &signals.Read7d, &signals.ActiveGoal, &signals.MainReplying)
	return signals, err
}
