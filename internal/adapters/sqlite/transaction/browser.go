package transaction

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const BrowserFields = `session_id, browser_run_id, COALESCE(work_id, ''), status, controller,
	title, url, reason, revision, created_at, updated_at, expires_at,
	runtime_kind, COALESCE(installation_id, ''),
	COALESCE((SELECT w.status FROM active_work_items w WHERE w.work_id=browser_runs.work_id
		AND w.session_id=browser_runs.session_id), ''),
 latest_screenshot_json IS NOT NULL,
 COALESCE((SELECT w.terminal_reason LIKE 'browser_report_needs_input%' FROM active_work_items w WHERE w.work_id=browser_runs.work_id AND w.session_id=browser_runs.session_id),0)`

func ScanBrowser(row common.Scanner) (browsercontract.Run, error) {
	var r browsercontract.Run
	err := row.Scan(&r.SessionID, &r.ID, &r.WorkID, &r.Status, &r.Controller,
		&r.Title, &r.URL, &r.Reason, &r.Revision, common.TimeInto(&r.CreatedAt), common.TimeInto(&r.UpdatedAt), common.TimeInto(&r.ExpiresAt), &r.Runtime, &r.DeviceID, &r.WorkStatus, &r.PreviewAvailable, &r.AwaitingInput)
	if errors.Is(err, sql.ErrNoRows) {
		return browsercontract.Run{}, recorderr.ErrNotFound
	}
	if err != nil {
		return browsercontract.Run{}, err
	}
	r.CreatedAt, r.UpdatedAt, r.ExpiresAt = r.CreatedAt.UTC(), r.UpdatedAt.UTC(), r.ExpiresAt.UTC()
	return r, nil
}

const BrowserWaitPhase = "waiting_browser"

func AppendBrowserUpdate(ctx context.Context, tx *common.Tx, run browsercontract.Run) error {
	data, err := json.Marshal(struct {
		RunID    string `json:"runId"`
		Revision int64  `json:"revision"`
	}{run.ID, run.Revision})
	if err != nil {
		return err
	}
	return AppendEvent(ctx, tx, run.SessionID, run.WorkID, "browser.updated", "", "", data)
}

// Refresh workStatus on visible cards without invalidating a viewer's input
// revision. Only a needs_input report changes the window itself.
func FinishBrowserWork(ctx context.Context, tx *common.Tx, work workdata.Work, needsInput bool) error {
	query := `SELECT ` + BrowserFields + ` FROM active_browser_runs AS browser_runs WHERE session_id=?1 AND work_id=?2 AND status IN ('ready','waiting_for_user')`
	if needsInput {
		query = `UPDATE browser_runs SET status='waiting_for_user',reason='browser_report_needs_input',revision=revision+1,updated_at=utc_now()
 WHERE session_id=?1 AND work_id=?2 AND status='ready' AND controller='assistant' RETURNING ` + BrowserFields
	}
	rows, err := tx.QueryContext(ctx, query, work.SessionID, work.ID)
	if err != nil {
		return err
	}
	runs, err := common.CollectRows(rows, func(row common.Scanner) (browsercontract.Run, error) { return ScanBrowser(row) })
	if err != nil {
		return err
	}
	for _, run := range runs {
		if err := AppendBrowserUpdate(ctx, tx, run); err != nil {
			return err
		}
	}
	return nil
}
