package activity

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
)

type storedStep struct {
	action              activitydata.Action
	hash, report, state string
}

func readSteps(ctx context.Context, tx *common.Tx, id string) (map[string]storedStep, error) {
	rows, err := tx.QueryContext(ctx, `SELECT presentation_json,source_sha256,report,summary_status FROM activity_actions WHERE thread_id=?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]storedStep{}
	for rows.Next() {
		var step storedStep
		var raw []byte
		if err = rows.Scan(&raw, &step.hash, &step.report, &step.state); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &step.action); err != nil {
			return nil, err
		}
		out[step.action.ID] = step
	}
	return out, rows.Err()
}

func ProjectActivity(ctx context.Context, tx *common.Tx, s activitydata.Snapshot) error {
	var previous []byte
	var phase string
	var headerWritten bool
	var seq int64
	err := tx.QueryRowContext(ctx, `SELECT t.presentation_json,t.change_event_seq,COALESCE(q.phase,''),COALESCE(q.has_header,0) FROM active_activity_threads t
 LEFT JOIN activity_monitor_tasks q ON q.work_id=t.thread_id WHERE t.thread_id=? AND t.session_id=?`, s.RootID, s.SessionID).Scan(&previous, &seq, &phase, &headerWritten)
	exists := err == nil
	if !exists && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	view := tx.Rules.Activity.Project(s)
	thread := view.Thread
	var old activitydata.Thread
	if exists {
		if err = json.Unmarshal(previous, &old); err != nil {
			return err
		}
		thread.Name = old.Name
		if phase == view.Phase {
			if headerWritten || thread.Status == "completed" {
				thread.Subtitle = old.Subtitle
				if thread.Status == "completed" {
					thread.StatusTitle = old.StatusTitle
				}
			}
			if thread.Status == "completed" {
				thread.FinishStatus, thread.FinishStatusReason, thread.FinishMessage = old.FinishStatus, old.FinishStatusReason, old.FinishMessage
			}
		}
	}
	thread.Follow(view.Sections)
	raw, _ := json.Marshal(thread)
	changed := !exists || thread != old
	if changed {
		// Use the work's database timestamp for the (created_at,thread_id) cursor.
		// The RFC3339 string in the public presentation sorts differently.
		if _, err = tx.ExecContext(ctx, `INSERT INTO activity_threads(thread_id,session_id,presentation_json,created_at)
 VALUES(?1,?2,?3,(SELECT created_at FROM active_work_items WHERE work_id=?1))
 ON CONFLICT(thread_id) DO UPDATE SET presentation_json=excluded.presentation_json,created_at=excluded.created_at`, s.RootID, s.SessionID, string(raw)); err != nil {
			return err
		}
	}
	for _, sec := range view.Sections {
		raw, _ := json.Marshal(sec)
		res, err := tx.ExecContext(ctx, `INSERT INTO activity_sections(thread_id,work_id,presentation_json) VALUES(?1,?2,?3)
 ON CONFLICT(thread_id,work_id) DO UPDATE SET presentation_json=excluded.presentation_json WHERE presentation_json<>excluded.presentation_json`, s.RootID, sec.Key, string(raw))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			changed = true
		}
	}
	steps, err := readSteps(ctx, tx, s.RootID)
	if err != nil {
		return err
	}
	update := activitydata.Delta{Count: len(view.Steps), ActivityID: s.RootID, Thread: &thread, Sections: view.Sections, Actions: []activitydata.Action{}, Removed: []string{}, Base: seq}
	for _, step := range view.Steps {
		prev := steps[step.ID]
		delete(steps, step.ID)
		a, ok, err := writeStep(ctx, tx, s.RootID, step, prev)
		if err != nil {
			return err
		}
		if ok {
			update.Actions = append(update.Actions, a)
		}
	}
	for id := range steps {
		if _, err = tx.ExecContext(ctx, `DELETE FROM activity_actions WHERE thread_id=? AND action_id=?`, s.RootID, id); err != nil {
			return err
		}
		update.Removed = append(update.Removed, id)
	}
	// A fresh phase supersedes only a header. A finish is scheduled on the
	// transition to terminal, never on a duplicate projection.
	finish := thread.Status == "completed" && thread.FinishStatus != "cancelled"
	header := ""
	if thread.FinishStatus == "cancelled" {
		header = view.Phase
		view.Result = ""
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO activity_monitor_tasks(work_id,is_dirty,phase,header_phase,is_finish_pending,request,result)
 VALUES(?1,0,?2,?3,?4,?5,?6) ON CONFLICT(work_id) DO UPDATE SET is_dirty=0,phase=excluded.phase,
 header_phase=CASE WHEN excluded.header_phase<>'' THEN excluded.header_phase ELSE header_phase END,
 has_header=CASE WHEN phase=excluded.phase THEN has_header ELSE 0 END,
 is_finish_pending=CASE WHEN phase=excluded.phase THEN is_finish_pending ELSE excluded.is_finish_pending END,
 request=excluded.request,result=CASE WHEN phase=excluded.phase THEN result ELSE excluded.result END`, s.RootID, view.Phase, header, finish, view.Request, view.Result)
	if err != nil {
		return err
	}
	if !changed && len(update.Actions) == 0 && len(update.Removed) == 0 {
		return nil
	}
	return publishActivity(ctx, tx, s.SessionID, update)
}

func writeStep(ctx context.Context, tx *common.Tx, id string, step activitydata.Step, old storedStep) (activitydata.Action, bool, error) {
	a := step.Action
	body, _ := json.Marshal([]string{a.Status, a.Title, a.Subtitle, step.Report})
	digest := sha256.Sum256(body)
	hash := hex.EncodeToString(digest[:])
	state := "fixed"
	if step.Summarize {
		state = "pending"
	}
	if hash == old.hash {
		a.Title, a.Subtitle = old.action.Title, old.action.Subtitle
		a.Index, a.Seq = old.action.Index, old.action.Seq
		if a == old.action {
			return a, false, nil
		}
		state, step.Report = old.state, old.report
	}
	raw, _ := json.Marshal(a)
	err := tx.QueryRowContext(ctx, `INSERT INTO activity_actions(action_id,thread_id,work_id,presentation_json,report,source_sha256,summary_status,position)
 SELECT ?1,?2,?3,?4,?5,?6,?7,COALESCE(max(position),0)+1 FROM activity_actions WHERE thread_id=?2
 ON CONFLICT(action_id) DO UPDATE SET presentation_json=excluded.presentation_json,report=excluded.report,source_sha256=excluded.source_sha256,summary_status=excluded.summary_status
 RETURNING position,action_seq`, a.ID, id, step.WorkID, string(raw), step.Report, hash, state).Scan(&a.Index, &a.Seq)
	return a, true, err
}

func publishActivity(ctx context.Context, tx *common.Tx, sid string, u activitydata.Delta) error {
	var seq int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO activity_events(session_id,thread_id,payload_json) VALUES(?1,?2,?3) RETURNING event_seq`, sid, u.ActivityID, common.JsonBind(u)).Scan(&seq); err != nil {
		return err
	}
	for _, action := range u.Actions {
		if _, err := tx.ExecContext(ctx, `UPDATE activity_actions SET presentation_json=?2,change_event_seq=?3 WHERE action_id=?1 AND thread_id=?4`, action.ID, common.JsonBind(action), seq, u.ActivityID); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `UPDATE activity_threads SET change_event_seq=?2 WHERE thread_id=?1`, u.ActivityID, seq)
	return err
}
