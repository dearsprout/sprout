package activity

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	data "github.com/dearsprout/sprout/internal/features/activity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	record "github.com/dearsprout/sprout/internal/shared/record"
)

// A writer coalesces runtime events independently of the observation lease.
func (s *ActivityStore) ProjectPendingActivities(ctx context.Context) error {
	return s.Write(ctx, func(tx *common.Tx) error { return projectDirty(ctx, tx) })
}

func projectDirty(ctx context.Context, tx *common.Tx) error {
	query := `SELECT work_id FROM activity_monitor_tasks WHERE is_dirty ORDER BY queued_at,work_id LIMIT 16`

	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, id := range ids {
		if err = projectRoot(ctx, tx, id); err != nil {
			return err
		}
	}
	return nil
}

func projectRoot(ctx context.Context, tx *common.Tx, id string) error {
	snap, err := ReadActivitySource(ctx, tx, id)
	if err != nil {
		return err
	}
	if len(snap.Tools) == 0 && len(snap.Works) == 1 && snap.Works[0].Kind == workdata.KindChat {
		var exists bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_activity_threads WHERE thread_id=?)`, id).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			_, err = tx.ExecContext(ctx, `DELETE FROM activity_monitor_tasks WHERE work_id=?`, id)
			return err
		}
	}
	return ProjectActivity(ctx, tx, snap)
}

func (s *ActivityStore) ClaimActivityMonitor(ctx context.Context, lease time.Duration) (data.Observation, error) {
	var task data.Observation
	err := s.Write(ctx, func(tx *common.Tx) error {
		if err := projectDirty(ctx, tx); err != nil {
			return err
		}
		if err := claimApprovalSummary(ctx, tx, &task, lease); err != nil || task.Token != "" {
			return err
		}
		var header, finish bool
		var raw []byte
		var result string
		err := tx.QueryRowContext(ctx, `SELECT q.work_id,q.phase,q.phase<>q.header_phase,q.is_finish_pending,q.request,q.result,t.presentation_json
 FROM activity_monitor_tasks q JOIN active_activity_threads t ON q.work_id=t.thread_id
 WHERE NOT q.is_dirty AND (q.lease_expires_at IS NULL OR q.lease_expires_at<=utc_now())
 AND (q.phase<>q.header_phase OR q.is_finish_pending OR EXISTS(
 SELECT 1 FROM activity_actions a WHERE a.thread_id=q.work_id AND a.summary_status='pending'))
 ORDER BY q.queued_at,q.work_id LIMIT 1`).Scan(&task.RootID, &task.Phase, &header, &finish, &task.Input.Request, &result, &raw)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		var th data.Thread
		if err = json.Unmarshal(raw, &th); err != nil {
			return err
		}
		if !header {
			if err = readBatch(ctx, tx, &task); err != nil {
				return err
			}
		}
		switch {
		case header:
			task.Kind = data.ThreadSummary
			task.Input.Title, task.Input.Status, task.Input.Progress = th.Name, th.Status, th.StatusTitle
			if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM activity_actions WHERE thread_id=?`, th.ID).Scan(&task.Input.StepCount); err != nil {
				return err
			}
		case len(task.Input.Steps) > 0:
			task.Kind = data.StepSummary
		case finish:
			task.Kind = data.FinishSummary
			task.Input.Title, task.Input.FinishStatus, task.Input.Result = th.Name, th.FinishStatus, result
		default:
			return record.ErrConflict
		}
		query := `SELECT substr(presentation_json->>'title',1,60) FROM activity_actions WHERE thread_id=?`
		if task.Kind == data.StepSummary {
			query += " AND summary_status='written'"
		}
		rows, err := tx.QueryContext(ctx, query+" ORDER BY position DESC LIMIT 10", task.RootID)
		if err != nil {
			return err
		}
		task.Input.RecentTitles = []string{}
		for rows.Next() {
			var title string
			if err = rows.Scan(&title); err != nil {
				rows.Close()
				return err
			}
			task.Input.RecentTitles = append(task.Input.RecentTitles, title)
		}
		if err = errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		slices.Reverse(task.Input.RecentTitles)
		task.Token = record.NewID()
		_, err = tx.ExecContext(ctx, `UPDATE activity_monitor_tasks SET lease_token=?,lease_expires_at=? WHERE work_id=?`, task.Token, common.TimeBind(time.Now().UTC().Add(lease)), task.RootID)
		return err
	})
	if err == nil && task.Token == "" {
		err = job.ErrNoWork
	}
	return task, err
}

func readBatch(ctx context.Context, tx *common.Tx, task *data.Observation) error {
	rows, err := tx.QueryContext(ctx, `SELECT position,source_sha256,substr(presentation_json->>'section_title',1,80),
 substr(presentation_json->>'title',1,72),presentation_json->>'status',CASE WHEN length(report)>420 THEN substr(report,1,300)||' … '||substr(report,-115) ELSE report END
 FROM activity_actions WHERE thread_id=? AND summary_status='pending' ORDER BY position LIMIT ?`, task.RootID, data.BatchSize)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var e data.Evidence
		if err = rows.Scan(&e.Index, &e.Hash, &e.Section, &e.Title, &e.Status, &e.Detail); err != nil {
			return err
		}
		task.Input.Steps = append(task.Input.Steps, e)
	}
	return rows.Err()
}

func (s *ActivityStore) FinishActivityMonitor(ctx context.Context, task data.Observation, summary *data.Summary) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		if task.Kind == data.ApprovalSummary {
			return finishApprovalSummary(ctx, tx, task, summary)
		}
		var dirty bool
		var sid string
		err := tx.QueryRowContext(ctx, `SELECT q.is_dirty,t.session_id FROM activity_monitor_tasks q JOIN active_activity_threads t ON q.work_id=t.thread_id
 WHERE q.work_id=? AND q.lease_token=? AND q.lease_expires_at>utc_now()`, task.RootID, task.Token).Scan(&dirty, &sid)
		if errors.Is(err, sql.ErrNoRows) {
			return record.ErrConflict
		}
		if err != nil {
			return err
		}
		if dirty {
			if err = projectRoot(ctx, tx, task.RootID); err != nil {
				return err
			}
		}
		var phase string
		if err = tx.QueryRowContext(ctx, `UPDATE activity_monitor_tasks SET lease_token=NULL,lease_expires_at=NULL,queued_at=utc_now() WHERE work_id=? RETURNING phase`, task.RootID).Scan(&phase); err != nil {
			return err
		}
		// New steps cannot invalidate already observed immutable receipts.
		if task.Kind != data.StepSummary && phase != task.Phase {
			return nil
		}
		th, seq, err := readActivityThread(ctx, tx, sid, task.RootID)
		if err != nil {
			return err
		}
		u := data.Delta{ActivityID: th.ID, Thread: &th, Base: seq, Actions: []data.Action{}, Removed: []string{}}
		switch task.Kind {
		case data.ThreadSummary:
			_, err = tx.ExecContext(ctx, `UPDATE activity_monitor_tasks SET header_phase=phase,has_header=? WHERE work_id=?`, summary != nil, th.ID)
			if summary != nil {
				th.Name, th.Subtitle = summary.Title, summary.Subtitle
				if th.Status != "running" && th.FinishStatus != "failed" {
					th.StatusTitle = summary.StatusTitle
				}
			}
		case data.FinishSummary:
			_, err = tx.ExecContext(ctx, `UPDATE activity_monitor_tasks SET is_finish_pending=0,result='' WHERE work_id=?`, th.ID)
			if summary != nil {
				th.FinishMessage, th.FinishStatusReason = summary.Message, summary.Reason
				if th.FinishStatus == "success" && summary.Status == "failed" {
					th.FinishStatus, th.StatusTitle = "failed", "未完成"
					th.Subtitle = summary.Message
				}
			}
		case data.StepSummary:
			if summary != nil && len(summary.Actions) != len(task.Input.Steps) {
				return record.ErrInvalid
			}
			for i, e := range task.Input.Steps {
				var raw []byte
				state, report := "fallback", ""
				if summary != nil {
					if summary.Actions[i].Index != e.Index {
						return record.ErrInvalid
					}
					state, report = "written", summary.Actions[i].Report
				}
				err = tx.QueryRowContext(ctx, `UPDATE activity_actions SET summary_status=?1,report=CASE WHEN ?1='written' THEN ?2 ELSE report END
 WHERE thread_id=?3 AND position=?4 AND source_sha256=?5 AND summary_status='pending' RETURNING presentation_json`, state, report, th.ID, e.Index, e.Hash).Scan(&raw)
				if errors.Is(err, sql.ErrNoRows) {
					err = nil
					continue
				}
				if err != nil {
					return err
				}
				if summary == nil {
					continue
				}
				var action data.Action
				if err = json.Unmarshal(raw, &action); err != nil {
					return err
				}
				action.Title, action.Subtitle = summary.Actions[i].Title, summary.Actions[i].Subtitle
				u.Actions = append(u.Actions, action)
			}
			if len(u.Actions) == 0 {
				return nil
			}
		default:
			return record.ErrInvalid
		}
		if err != nil || summary == nil {
			return err
		}
		if u.Sections, err = readActivitySections(ctx, tx, th.ID, false); err != nil {
			return err
		}
		th.Follow(u.Sections)
		if task.Kind != data.StepSummary {
			raw, _ := json.Marshal(th)
			if _, err = tx.ExecContext(ctx, `UPDATE activity_threads SET presentation_json=? WHERE thread_id=?`, string(raw), th.ID); err != nil {
				return err
			}
		}
		if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM activity_actions WHERE thread_id=?`, th.ID).Scan(&u.Count); err != nil {
			return err
		}
		return publishActivity(ctx, tx, sid, u)
	})
}
