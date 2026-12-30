package activity

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	data "github.com/dearsprout/sprout/internal/features/activity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/job/progress"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

// TrackProgress is scoped to one claim. Storage failure must never restart an
// inference or repeat a tool. A new lease starts with no previous live scope.
func (s *ActivityStore) TrackProgress(ctx context.Context, w workdata.Work) (*progress.Tracker, func()) {
	var saved progress.Snapshot
	var threadID string
	err := s.Pool.QueryRowContext(ctx, transaction.ActivityRoot+`
 SELECT work_id, COALESCE((SELECT payload_json FROM work_records WHERE work_id=?1 AND domain='progress'),'{}')
 FROM root`, w.ID).Scan(&threadID, common.JsonInto(&saved))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		telemetry.Logger(ctx).WarnContext(ctx, "progress read failed", telemetry.Failure(err))
	}
	if w.Resume != nil {
		cp := w.Resume.Cursor
		if saved.Generation == 0 {
			saved.Calls = cp.Attempts
			saved.Tokens = cp.Usage.InputTokens + cp.Usage.OutputTokens
		}
	}
	saved.Generation = w.Generation
	// Never classify a previously interrupted operation as completed by a new lease.
	saved.Current = progress.Step{Kind: progress.Preparing, Started: w.UpdatedAt, Last: w.UpdatedAt}
	key := common.ProgressKey{ID: w.ID, Generation: w.Generation}
	tracker := progress.New(saved, func(view progress.Snapshot, change bool) {
		if ctx.Err() != nil {
			return
		}
		err := s.Write(ctx, func(tx *common.Tx) error {
			if _, err := transaction.AssertLease(ctx, tx, w); err != nil {
				return err
			}
			if err := transaction.StoreDomain(ctx, tx, w.ID, "progress", view); err != nil {
				return err
			}
			if !change {
				return nil
			}
			return publishProgress(ctx, tx, w, threadID, view.Current)
		})
		if err != nil && !errors.Is(err, job.ErrLease) && ctx.Err() == nil {
			telemetry.Logger(ctx).WarnContext(ctx, "progress write failed", telemetry.Failure(err))
		}
	})
	s.LiveProgress.Store(key, tracker)
	return tracker, func() { s.LiveProgress.CompareAndDelete(key, tracker) }
}

// Do not re-read transcripts or schedule a summary for a progress change.
func publishProgress(ctx context.Context, tx *common.Tx, w workdata.Work, id string, step progress.Step) error {
	key := w.ID
	if w.DelegationContinuation || w.ConnectorContinuation != "" {
		key = id
	}
	var exists int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM activity_sections WHERE thread_id=? AND work_id=?`, id, key).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		// Admission already queued the initial projection. Pure chat never
		// gets an activity solely because a provider began responding.
		return nil
	}
	if err != nil {
		return err
	}
	thread, seq, err := readActivityThread(ctx, tx, w.SessionID, id)
	if err != nil || thread.Status != "running" {
		return err
	}
	sections, err := readActivitySections(ctx, tx, id, false)
	if err != nil {
		return err
	}
	current := workdata.PublicStep(step, tx.Rules.Activity.Displays[step.Tool])
	for i := range sections {
		sec := &sections[i]
		if sec.Key != key {
			continue
		}
		if v := sec.Current; v != nil && v.Kind == current.Kind && v.Tool == current.Tool && v.Phase == current.Phase && v.Started.Equal(current.Started) {
			return nil
		}
		sec.Status, sec.Current = "running", current
		raw, _ := json.Marshal(sec)
		if _, err = tx.ExecContext(ctx, `UPDATE activity_sections SET presentation_json=? WHERE thread_id=? AND work_id=?`, string(raw), id, key); err != nil {
			return err
		}
	}
	thread.Follow(sections)
	raw, _ := json.Marshal(thread)
	if _, err = tx.ExecContext(ctx, `UPDATE activity_threads SET presentation_json=? WHERE thread_id=?`, string(raw), id); err != nil {
		return err
	}
	u := data.Delta{ActivityID: id, Thread: &thread, Sections: sections, Base: seq, Actions: []data.Action{}, Removed: []string{}}
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM activity_actions WHERE thread_id=?`, id).Scan(&u.Count); err != nil {
		return err
	}
	return publishActivity(ctx, tx, w.SessionID, u)
}
