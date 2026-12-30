package feed

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"time"
)

func (s *FeedStore) FeedSchedule(ctx context.Context) (feeddata.Schedule, error) {
	return transaction.ReadFeedSchedule(s.Pool.QueryRowContext(ctx, transaction.FeedScheduleQuery))
}

func (s *FeedStore) SetFeedSchedule(ctx context.Context, input feeddata.Schedule) (feeddata.Schedule, error) {
	return s.SetFeedScheduleForOperation(ctx, input, "")
}

func (s *FeedStore) SetFeedScheduleForOperation(ctx context.Context, input feeddata.Schedule, operationID string) (feeddata.Schedule, error) {
	var result feeddata.Schedule
	if err := input.Validate(); err != nil {
		return result, err
	}
	err := s.Write(ctx, func(tx *common.Tx) error {
		if operationID != "" {
			if !feeddata.ValidID(operationID) {
				return recorderr.ErrInvalid
			}
			replayed, err := replayFeedOperation(ctx, tx, operationID, "schedule", input, &result)
			if err != nil || replayed {
				return err
			}
		}
		original := input
		current, err := transaction.ReadFeedSchedule(tx.QueryRowContext(ctx, transaction.FeedScheduleQuery))
		if err != nil {
			return err
		}
		if !input.NotifyEditionSet {
			input.NotifyEdition = current.NotifyEdition
		}
		if input.Policy == "" {
			input.Policy = current.Policy
		}
		if current.NotifyEdition == input.NotifyEdition && current.Enabled == input.Enabled && current.Time == input.Time && current.TimeZone == input.TimeZone && current.Policy == input.Policy {
			result = current
			if operationID != "" {
				return recordFeedOperation(ctx, tx, operationID, "schedule", original, result)
			}
			return nil
		}
		timingChanged := current.Enabled != input.Enabled || current.Time != input.Time || current.TimeZone != input.TimeZone || current.Policy != input.Policy
		if current.Revision != input.Revision || (timingChanged && (current.Policy == feeddata.ScheduleSystem || input.Policy == feeddata.ScheduleSystem)) {
			return recorderr.ErrConflict
		}
		result, err = transaction.WriteFeedSchedule(ctx, tx, input)
		if err == nil && operationID != "" {
			err = recordFeedOperation(ctx, tx, operationID, "schedule", original, result)
		}
		return err
	})
	return result, err
}

func (s *FeedStore) TickFeed(ctx context.Context, candidates []string) error {
	return s.TickFeedAt(ctx, candidates, time.Now)
}

const feedTriggersQuery = `SELECT ` + transaction.FeedScheduleFields + `,
	(SELECT pending_revision FROM feed_preferences WHERE singleton AND pending_revision=revision),
	COALESCE((SELECT pending_locale FROM feed_preferences WHERE singleton AND pending_revision=revision),'')
	FROM feed_schedule WHERE singleton`

type feedTriggers struct {
	schedule      feeddata.Schedule
	briefRevision *int64
	briefLocale   string
}

func readFeedTriggers(row common.Scanner) (feedTriggers, error) {
	var result feedTriggers
	schedule := &result.schedule
	err := row.Scan(&schedule.NotifyEdition, &schedule.Enabled, &schedule.Time, &schedule.TimeZone, &schedule.Revision, common.TimeInto(&schedule.UpdatedAt), &schedule.Policy, &schedule.PhaseSeed,
		&result.briefRevision, &result.briefLocale)
	return result, err
}

func (s *FeedStore) TickFeedAt(ctx context.Context, candidates []string, now func() time.Time) error {
	initial, err := readFeedTriggers(s.Pool.QueryRowContext(ctx, feedTriggersQuery))
	if err != nil {
		return err
	}
	at := now()
	candidate, err := s.Rules.Feed.Schedule.Candidate(initial.schedule, at)
	if err != nil {
		return err
	}
	if candidate == nil && initial.briefRevision == nil {
		// Usually only one slot can be waiting. The indexed predicate avoids
		// the writer lock on idle scheduler ticks.
		var expired bool
		err := s.Pool.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM feed_schedule_slots
			WHERE status='waiting' AND closes_at <= ?1)`, common.TimeBind(at)).Scan(&expired)
		if err != nil || !expired {
			return err
		}
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		current, err := readFeedTriggers(tx.QueryRowContext(ctx, feedTriggersQuery))
		if err != nil {
			return err
		}
		at := now()
		if _, err := tx.ExecContext(ctx, `UPDATE feed_schedule_slots SET status='expired',reason='slot_expired',updated_at=utc_now()
			WHERE status='waiting' AND closes_at <= ?1`, common.TimeBind(at)); err != nil {
			return err
		}
		candidate, err := tx.Rules.Feed.Schedule.Candidate(current.schedule, at)
		if err != nil {
			return err
		}
		facts, err := readSlotFacts(ctx, tx, current.schedule, candidate, at)
		if err != nil {
			return err
		}
		f := feeddata.ScheduleFacts{SlotFacts: facts, Brief: current.briefRevision != nil, Models: len(candidates) > 0}
		f.Active, err = feedWorkActive(ctx, tx)
		if err != nil {
			return err
		}
		if f.Active {
			err = tx.QueryRowContext(ctx, `SELECT f.work_id,w.status FROM feed_runs f JOIN active_work_items w USING(work_id)
 WHERE f.trigger_kind='visit' AND w.status IN ('queued','running')
 AND NOT EXISTS (SELECT 1 FROM feed_runs other JOIN active_work_items running USING(work_id)
 WHERE running.status IN ('queued','running') AND other.work_id<>f.work_id) LIMIT 1`).Scan(&f.VisitID, &f.VisitState)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		plan, err := tx.Rules.Feed.Schedule.Plan(f, at)
		if err != nil {
			return err
		}
		if plan.CancelID != "" {
			if err := transaction.CancelWork(ctx, tx, plan.CancelID); err != nil {
				return err
			}
		}
		if plan.WaitReason != "" {
			if err := recordFeedSlot(ctx, tx, current.schedule, *candidate, plan.Lane, "waiting", plan.WaitReason, ""); err != nil {
				return err
			}
		}
		if !plan.Admit {
			return nil
		}
		run, err := admitBackgroundFeed(ctx, tx, candidates, FeedAdmission{Trigger: plan.Trigger, scheduledSlot: plan.Slot, locale: current.briefLocale})
		if err != nil {
			return err
		}
		if plan.Slot != "" {
			if run == nil {
				return recordFeedSlot(ctx, tx, current.schedule, *candidate, plan.Lane, "waiting", "primary_unavailable", "")
			}
			if err := recordFeedSlot(ctx, tx, current.schedule, *candidate, plan.Lane, "admitted", "", run.ID); err != nil {
				return err
			}
		}
		if run != nil && plan.ConsumeBrief {
			return consumeFeedBrief(ctx, tx, current.briefRevision)
		}
		return nil
	})
}

func consumeFeedBrief(ctx context.Context, tx *common.Tx, revision *int64) error {
	if revision == nil {
		return nil
	}
	_, err := tx.ExecContext(ctx, `UPDATE feed_preferences SET pending_revision=NULL,pending_locale=NULL
		WHERE singleton AND pending_revision=?1`, *revision)
	return err
}

func feedScheduleKey(c feeddata.ScheduleCandidate) string {
	if c.Lane == feeddata.LaneEdition && !c.System {
		return "edition:" + c.LocalDay
	}
	return fmt.Sprintf("hour:%s#%02d", c.LocalDay, c.Hour)
}

func recordFeedSlot(ctx context.Context, tx *common.Tx, schedule feeddata.Schedule, c feeddata.ScheduleCandidate, lane, status, reason, workID string) error {
	if lane == "wire" {
		lane = "continuation"
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO feed_schedule_slots (slot_id,lane,policy,schedule_revision,opens_at,closes_at,status,reason,work_id)
		VALUES (?1,?2,?3,?4,?5,?6,?7,?8,NULLIF(?9,''))
		ON CONFLICT (slot_id) DO UPDATE SET lane=excluded.lane,policy=excluded.policy,schedule_revision=excluded.schedule_revision,
		opens_at=excluded.opens_at,closes_at=excluded.closes_at,status=excluded.status,reason=excluded.reason,work_id=excluded.work_id,updated_at=utc_now()
		WHERE feed_schedule_slots.status<>'admitted' AND
		(feed_schedule_slots.status,feed_schedule_slots.reason,feed_schedule_slots.opens_at)
		IS DISTINCT FROM (excluded.status,excluded.reason,excluded.opens_at)`,
		feedScheduleKey(c), lane, schedule.Policy, schedule.Revision, common.TimeBind(c.OpensAt), common.TimeBind(c.ClosesAt), status, reason, workID)
	return err
}

func availableFeedSlot(ctx context.Context, tx *common.Tx, schedule feeddata.Schedule, candidate feeddata.ScheduleCandidate, at time.Time) (lane, reason string, err error) {
	f, err := readSlotFacts(ctx, tx, schedule, &candidate, at)
	if err != nil {
		return "", "", err
	}
	return tx.Rules.Feed.Schedule.Lane(f)
}

func readSlotFacts(ctx context.Context, tx *common.Tx, schedule feeddata.Schedule, c *feeddata.ScheduleCandidate, at time.Time) (feeddata.SlotFacts, error) {
	controls, err := readFeedControls(ctx, tx)
	f := feeddata.SlotFacts{Schedule: schedule, Candidate: c, Controls: controls}
	if err != nil || c == nil {
		return f, err
	}
	candidate := *c
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM feed_schedule_slots WHERE slot_id=?1 AND status='admitted')
		OR EXISTS (SELECT 1 FROM feed_runs WHERE slot_id=?2 OR
			(?3 AND NOT ?6 AND substr(slot_id,1,11)=?4||'T') OR
			(?6 AND substr(slot_id,1,13)=?4||'T'||?5) OR
			((?6 OR NOT ?3) AND (substr(slot_id,1,16)='pulse:'||?4 OR substr(slot_id,1,15)='wire:'||?4)
				AND substr(slot_id,-3)='#'||?5))`,
		feedScheduleKey(candidate), candidate.Slot, candidate.Lane == feeddata.LaneEdition,
		candidate.LocalDay, fmt.Sprintf("%02d", candidate.Hour), candidate.System).Scan(&f.Used)
	if err != nil || f.Used {
		return f, err
	}
	if schedule.Policy == feeddata.ScheduleSystem {
		f.Signals, err = readSystemSignals(ctx, tx, at)
		if errors.Is(err, sql.ErrNoRows) {
			f.Unresolved = true
			err = nil
		}
		return f, err
	}
	if schedule.Policy != feeddata.ScheduleActivity || c.Lane == feeddata.LaneEdition {
		return f, nil
	}
	location, err := time.LoadLocation(schedule.TimeZone)
	if err != nil {
		return f, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT visited_at FROM feed_visits WHERE visited_at BETWEEN ?1 AND ?2
		UNION ALL SELECT seen_at FROM feed_post_reads WHERE seen_at BETWEEN ?1 AND ?2
		UNION ALL SELECT created_at FROM feed_events WHERE created_at BETWEEN ?1 AND ?2
		AND kind IN ('reaction_changed','discussion_recorded','share_recorded')`, common.TimeBind(at.Add(-tx.Rules.Feed.Schedule.ActivityWindow)), common.TimeBind(at))
	if err != nil {
		return f, err
	}
	days := map[string]struct{}{}
	for rows.Next() {
		var observed common.Time
		if err = rows.Scan(&observed); err != nil {
			rows.Close()
			return f, err
		}
		days[observed.In(location).Format(time.DateOnly)] = struct{}{}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return f, err
	}
	f.ActivityDays = len(days)
	err = tx.QueryRowContext(ctx, `SELECT
		(SELECT revision>0 FROM feed_preferences WHERE singleton),
		EXISTS (SELECT 1 FROM feed_runs f JOIN active_work_items w USING(work_id) WHERE w.created_at>?1 AND w.created_at<=?2),
		(SELECT count(*) FROM feed_runs WHERE substr(slot_id,1,17)='pulse:'||?3||'@'),
		(SELECT count(*) FROM feed_runs WHERE substr(slot_id,1,16)='wire:'||?3||'@')`, common.TimeBind(at.Add(-tx.Rules.Feed.Schedule.Cooldown)), common.TimeBind(at), candidate.LocalDay).Scan(&f.Signals.Customized, &f.Recent, &f.Pulses, &f.Wires)
	if err != nil {
		return f, err
	}
	return f, nil
}

func admitBackgroundFeed(ctx context.Context, tx *common.Tx, candidates []string, admission FeedAdmission) (*feeddata.Run, error) {
	var sessionID string
	err := tx.QueryRowContext(ctx, transaction.FeedPrimaryQuery).Scan(&sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	run, err := SubmitFeedRun(ctx, tx, feeddata.RunRequest{
		ID:           recorderr.NewID(),
		SessionID:    sessionID,
		Instruction:  feeddata.ScheduledBrief,
		ModelRequest: &workdata.ModelRequest{Candidates: candidates},
	}, admission)
	if err != nil {
		return nil, err
	}
	return &run, nil
}

func feedWorkActive(ctx context.Context, tx *common.Tx) (bool, error) {
	var active bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM feed_runs f JOIN active_work_items w USING(work_id)
		WHERE w.status IN ('queued','running'))`).Scan(&active)
	return active, err
}
