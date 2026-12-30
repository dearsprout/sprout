package browser

import (
	"context"
	"database/sql"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	browser "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// Called inside the same writer transaction as the controller transition. The
// revision check and window rebind serialize return, repeated taps and dispatch.
func continueReturnedBrowser(ctx context.Context, tx *common.Tx, previous, current browser.Run) (browser.Run, error) {
	if previous.Controller != browser.User || current.Controller != browser.Assistant ||
		current.Status != browser.Ready || !previous.AwaitingInput || current.WorkID == "" {
		return current, nil
	}
	old, err := transaction.ResumeWork(ctx, tx, tx.QueryRowContext(ctx, transaction.WorkSelect+" WHERE w.session_id=?1 AND w.work_id=?2", current.SessionID, current.WorkID))
	if err != nil {
		return current, err
	}
	parent, err := transaction.ResumeWork(ctx, tx, tx.QueryRowContext(ctx, transaction.WorkSelect+` WHERE w.session_id=?1 AND w.work_id=?2
 AND COALESCE(json_extract(w.metadata_json,'$.activityStopped'),0)=0
 AND EXISTS(SELECT 1 FROM active_sessions WHERE session_id=?1 AND archived_at IS NULL)
 AND EXISTS(SELECT 1 FROM active_browser_runs WHERE session_id=?1 AND browser_run_id=?3 AND expires_at>utc_now())`,
		current.SessionID, old.DelegationRecipientID, current.ID))
	if errors.Is(err, sql.ErrNoRows) {
		return current, nil
	}
	if err != nil {
		return current, err
	}
	input, resume := tx.Rules.Delegation.BrowserReturn(parent, old, current, recorderr.NewID())
	if !resume {
		return current, nil
	}
	var next workdata.Work
	if err := transaction.Submit(ctx, tx, input, &next); err != nil {
		return current, err
	}
	return transaction.ScanBrowser(tx.QueryRowContext(ctx, `UPDATE browser_runs SET work_id=?3
 WHERE session_id=?1 AND browser_run_id=?2 RETURNING `+transaction.BrowserFields, current.SessionID, current.ID, next.ID))
}
