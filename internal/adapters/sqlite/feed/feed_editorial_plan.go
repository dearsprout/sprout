package feed

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func (s *FeedStore) FeedEditorialPlan(ctx context.Context, work workdata.Work) (feeddata.Plan, error) {
	plan := feeddata.Plan{Instruction: work.Text}
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return plan, err
	}
	defer func() { _ = tx.Rollback() }()
	var scheduledSlot string
	err = tx.QueryRowContext(ctx, `SELECT prompt_snapshot,prompt_revision,`+feedTriggerSQL+`,COALESCE(slot_id,''),COALESCE(locale,''),coverage_snapshot_json,feedback_snapshot_json,feedback_revision,COALESCE(f.source_url,''),
		EXISTS(SELECT 1 FROM feed_schedule_slots slot WHERE slot.work_id=f.work_id AND slot.policy='system')
		FROM feed_runs f JOIN active_work_items w USING(work_id) WHERE f.work_id=?1 AND w.session_id=?2`, work.ID, work.SessionID).Scan(&plan.Prompt, &plan.PromptRevision, &plan.Trigger, &scheduledSlot, &plan.Locale, common.JsonInto(&plan.Coverage), common.JsonInto(&plan.Feedback), &plan.FeedbackRevision, &plan.SourceURL, &plan.SystemSchedule)
	if err != nil {
		return plan, transaction.Missing(err)
	}
	plan.Edition, err = readFeedEdition(ctx, tx)
	if err != nil {
		return plan, err
	}
	plan.ScheduledLane = feeddata.ScheduledLane(scheduledSlot)
	if plan.Trigger == feeddata.TriggerVisit || plan.ScheduledLane == feeddata.LanePulse {
		plan.PulseFacts, err = readPulseFacts(ctx, tx, plan.Edition.At)
		if err != nil {
			return plan, err
		}
	}
	plan.ReaderContext, err = readFeedReaderContext(ctx, tx, work.SessionID)
	if err != nil {
		return plan, err
	}
	return plan, tx.Commit()
}

func readPulseFacts(ctx context.Context, tx *common.Tx, at time.Time) (*feeddata.PulseFacts, error) {
	from, until := common.TimeBind(at.Add(-feeddata.PulseHistoryWindow)), common.TimeBind(at)
	var facts feeddata.PulseFacts
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM active_feed_posts
		WHERE origin='generated' AND published_at BETWEEN ?1 AND ?2`, from, until).Scan(&facts.Published24h); err != nil {
		return nil, err
	}
	// The correspondent's frozen input retains the public assignment even if
	// the story changed topics. Only a search receipt proves it was researched.
	rows, err := tx.QueryContext(ctx, `SELECT i.payload_json->>'$.assignment.topic', f.terminal_reason, w.terminalized_at
		FROM feed_runs f JOIN active_work_items w USING(work_id)
		JOIN feed_records i ON i.work_id=f.work_id AND i.record_id='input/correspondent/research'
		JOIN feed_records r ON r.work_id=f.work_id AND r.record_id='reading/correspondent'
		WHERE f.is_closed_empty AND w.status='completed' AND w.terminalized_at BETWEEN ?1 AND ?2
		AND (f.trigger_kind='visit' OR f.slot_id LIKE 'pulse:%')
		AND trim(i.payload_json->>'$.assignment.topic')<>'' AND json_array_length(r.payload_json,'$.searches')>0
		ORDER BY w.terminalized_at DESC, f.work_id DESC LIMIT 8`, from, until)
	if err != nil {
		return nil, err
	}
	facts.RecentMisses, err = common.CollectRows(rows, func(row common.Scanner) (feeddata.PulseMiss, error) {
		var m feeddata.PulseMiss
		err := row.Scan(&m.Topic, &m.Reason, common.TimeInto(&m.At))
		return m, err
	})
	return &facts, err
}

// Use only the current primary conversation's own evidence. General history
// helpers also include fork prefixes, which must not cross this boundary.
// This packet is editorial input to the configured model, never search input.
func readFeedReaderContext(ctx context.Context, tx *common.Tx, sessionID string) (*feeddata.ReaderContext, error) {
	packet := &feeddata.ReaderContext{Items: []feeddata.ReaderContextItem{}}
	err := tx.QueryRowContext(ctx, `SELECT utc_now() FROM active_session_settings p
		JOIN active_sessions s USING(session_id)
		WHERE p.session_id=?1 AND p.is_primary AND s.archived_at IS NULL`, sessionID).Scan(common.TimeInto(&packet.ObservedAt))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	packet.ObservedAt = packet.ObservedAt.UTC()
	if err := tx.Rules.Feed.AppendMemory(common.TransactionContext(tx), packet); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, transaction.FeedReaderGoalsQuery+` ORDER BY updated_at DESC NULLS LAST,goal_id LIMIT ?2`,
		sessionID, transaction.FeedReaderGoalLimit, transaction.FeedReaderTextBytes)
	if err != nil {
		return nil, err
	}
	goals, err := common.CollectRows(rows, func(row common.Scanner) (feeddata.ReaderContextItem, error) {
		return transaction.ReadFeedReaderGoal(row, sessionID)
	})
	if err != nil {
		return nil, err
	}
	packet.Items = append(packet.Items, goals...)
	return packet, nil
}

func readFeedEdition(ctx context.Context, tx *common.Tx) (*feeddata.Edition, error) {
	var at time.Time
	var zone string
	if err := tx.QueryRowContext(ctx, `SELECT utc_now(),time_zone FROM feed_schedule WHERE singleton`).Scan(common.TimeInto(&at), &zone); err != nil {
		return nil, err
	}
	edition, err := tx.Rules.Feed.NewEdition(at, zone)
	if err != nil {
		return nil, err
	}
	return &edition, nil
}
