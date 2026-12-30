package feed

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *FeedStore) FeedStatus(ctx context.Context, modelsAvailable bool) (feeddata.Status, error) {
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return feeddata.Status{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var status feeddata.Status
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision),0) FROM feed_events`).Scan(&status.Revision); err != nil {
		return feeddata.Status{}, err
	}
	triggers, err := readFeedTriggers(tx.QueryRowContext(ctx, feedTriggersQuery))
	if err != nil {
		return feeddata.Status{}, err
	}
	controls, err := readFeedControls(ctx, tx)
	if err != nil {
		return status, err
	}
	status.Schedule = triggers.schedule
	now := time.Now()
	status.Posts, err = status.Schedule.PostStats(now, func(from, until time.Time) (feeddata.PostCounts, error) {
		var counts feeddata.PostCounts
		err := tx.QueryRowContext(ctx, `SELECT COUNT(*),
			COUNT(*) FILTER (WHERE published_at>=?1 AND published_at<?2),
			MIN(published_at),MAX(published_at) FROM active_feed_posts`,
			common.TimeBind(from), common.TimeBind(until)).
			Scan(&counts.Total, &counts.Today, common.TimeInto(&counts.First), common.TimeInto(&counts.Last))
		return counts, err
	})
	if err != nil {
		return feeddata.Status{}, err
	}
	status.GenerationPaused = controls.Disabled
	status.PendingBriefRevision = triggers.briefRevision
	status.LatestRun, err = optionalFeedRun(tx.QueryRowContext(ctx, feedRunSelect+` ORDER BY w.created_at DESC,f.work_id DESC LIMIT 1`))
	if err != nil {
		return feeddata.Status{}, err
	}
	status.ActiveRun, err = optionalFeedRun(tx.QueryRowContext(ctx, feedRunSelect+` WHERE w.status IN ('queued','running')
		ORDER BY (w.status='running') DESC,w.created_at,f.work_id LIMIT 1`))
	if err != nil {
		return feeddata.Status{}, err
	}
	status.RefreshInProgress = status.ActiveRun != nil
	var slot feeddata.ScheduleSlot
	err = tx.QueryRowContext(ctx, `SELECT lane,policy,opens_at,closes_at,status,reason
		FROM feed_schedule_slots ORDER BY opens_at DESC,slot_id LIMIT 1`).
		Scan(&slot.Lane, &slot.Policy, common.TimeInto(&slot.OpensAt), common.TimeInto(&slot.ClosesAt), &slot.Status, &slot.Reason)
	if err == nil {
		if slot.Lane == "continuation" {
			slot.Lane = "wire"
		}
		status.LastScheduleSlot = &slot
	} else if !errors.Is(err, sql.ErrNoRows) {
		return status, err
	}
	if modelsAvailable && triggers.schedule.Enabled && !status.RefreshInProgress && !controls.Disabled && !controls.Holdout {
		var hasPrimary bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(`+transaction.FeedPrimaryQuery+`)`).Scan(&hasPrimary); err != nil {
			return feeddata.Status{}, err
		}
		if hasPrimary {
			status.NextScheduledAt, err = nextFeedSchedule(ctx, tx, triggers.schedule, now)
			if err != nil {
				return feeddata.Status{}, err
			}
		}
	}
	return status, tx.Commit()
}

func optionalFeedRun(row common.Scanner) (*feeddata.Run, error) {
	run, err := readFeedRun(row)
	if err != nil {
		if errors.Is(err, recorderr.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &run, nil
}

func (s *FeedStore) VisitFeed(ctx context.Context, candidates []string, locale string) (feeddata.Visit, error) {
	return s.VisitFeedAt(ctx, candidates, locale, time.Now)
}

func (s *FeedStore) VisitFeedAt(ctx context.Context, candidates []string, locale string, now func() time.Time) (feeddata.Visit, error) {
	return s.observeFeedVisit(ctx, recorderr.NewID(), candidates, locale, now)
}

func (s *FeedStore) VisitFeedWithID(ctx context.Context, id string, candidates []string, locale string) (feeddata.Visit, error) {
	return s.observeFeedVisit(ctx, id, candidates, locale, time.Now)
}

func (s *FeedStore) observeFeedVisit(ctx context.Context, id string, candidates []string, locale string, now func() time.Time) (feeddata.Visit, error) {
	var result feeddata.Visit
	if !feeddata.ValidID(id) || len(locale) > 128 {
		return result, recorderr.ErrInvalid
	}
	err := s.Write(ctx, func(tx *common.Tx) error {
		var storedLocale string
		err := tx.QueryRowContext(ctx, `SELECT locale,result_json FROM feed_visits WHERE visit_id=?1`, id).Scan(&storedLocale, common.JsonInto(&result))
		if err == nil {
			if locale != storedLocale {
				return recorderr.ErrConflict
			}
			result.Replayed = true
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		at := now()
		if _, err := tx.ExecContext(ctx, `INSERT INTO feed_visits (visit_id,visited_at,locale,result_json) VALUES(?1,?2,?3,'{}')`, id, common.TimeBind(at), locale); err != nil {
			return err
		}
		result, err = evaluateFeedVisit(ctx, tx, candidates, locale, at)
		if err != nil {
			return err
		}
		data, err := json.Marshal(result)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE feed_visits SET result_json=?2 WHERE visit_id=?1`, id, string(data))
		return err
	})
	return result, err
}

func evaluateFeedVisit(ctx context.Context, tx *common.Tx, candidates []string, locale string, at time.Time) (feeddata.Visit, error) {
	controls, err := readFeedControls(ctx, tx)
	if err != nil {
		return feeddata.Visit{}, err
	}
	current, err := readFeedTriggers(tx.QueryRowContext(ctx, feedTriggersQuery))
	if err != nil {
		return feeddata.Visit{}, err
	}
	f := feeddata.VisitFacts{Controls: controls, Models: len(candidates) > 0, Brief: current.briefRevision != nil, System: current.schedule.Policy == feeddata.ScheduleSystem}
	if f.System {
		f.Signals, err = readSystemSignals(ctx, tx, at)
	} else {
		err = tx.QueryRowContext(ctx, `SELECT revision>0 FROM feed_preferences WHERE singleton`).Scan(&f.Signals.Customized)
	}
	if err != nil {
		return feeddata.Visit{}, err
	}
	f.Active, err = feedWorkActive(ctx, tx)
	if err != nil {
		return feeddata.Visit{}, err
	}
	day, err := current.schedule.VisitDay(at)
	if err != nil {
		return feeddata.Visit{}, err
	}
	policy := tx.Rules.Feed.Schedule
	if err := tx.QueryRowContext(ctx, `SELECT
 EXISTS(SELECT 1 FROM feed_runs WHERE visit_date=?1),
 EXISTS(SELECT 1 FROM feed_runs f JOIN active_work_items w USING(work_id) WHERE w.created_at BETWEEN ?2 AND ?3)`,
		day, common.TimeBind(at.Add(-policy.VisitInterval)), common.TimeBind(at)).Scan(&f.Used, &f.Recent); err != nil {
		return feeddata.Visit{}, err
	}
	if d := policy.Visit(f, at); !d.Admit {
		return feeddata.Visit{Reason: d.Reason}, nil
	}
	f.Next, err = nextFeedSchedule(ctx, tx, current.schedule, at)
	if err != nil {
		return feeddata.Visit{}, err
	}
	if d := policy.Visit(f, at); !d.Admit {
		return feeddata.Visit{Reason: d.Reason}, nil
	}
	run, err := admitBackgroundFeed(ctx, tx, candidates, FeedAdmission{Trigger: feeddata.TriggerVisit, visitDay: day, locale: locale})
	if err != nil {
		return feeddata.Visit{}, err
	}
	if run == nil {
		return feeddata.Visit{Reason: "primary_unavailable"}, nil
	}
	return feeddata.Visit{Admitted: true, Run: run}, nil
}

func nextFeedSchedule(ctx context.Context, tx *common.Tx, schedule feeddata.Schedule, now time.Time) (*time.Time, error) {
	return schedule.NextAvailable(now, func(c feeddata.ScheduleCandidate, at time.Time) (string, error) {
		_, reason, err := availableFeedSlot(ctx, tx, schedule, c, at)
		return reason, err
	})
}
