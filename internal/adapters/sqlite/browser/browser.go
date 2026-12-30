package browser

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *BrowserStore) BrowserRuns(ctx context.Context, session string) ([]browsercontract.Run, error) {
	rows, err := s.Pool.QueryContext(ctx, `
		SELECT `+transaction.BrowserFields+` FROM active_browser_runs AS browser_runs
		WHERE session_id=?1 AND EXISTS (
			SELECT 1 FROM active_sessions a WHERE a.session_id=browser_runs.session_id AND a.archived_at IS NULL
		)
		ORDER BY status IN ('starting','ready','waiting_for_user') DESC, updated_at DESC, browser_run_id
		LIMIT 100`, session)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []browsercontract.Run{}
	for rows.Next() {
		run, err := transaction.ScanBrowser(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, run)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(result) == 0 {
		var exists bool
		err := s.Pool.QueryRowContext(ctx, `
			SELECT EXISTS (SELECT 1 FROM active_sessions a JOIN active_session_settings p USING(session_id)
			WHERE a.session_id=?1 AND a.archived_at IS NULL)`, session).Scan(&exists)
		if err != nil {
			return nil, err
		}
		if !exists {
			return nil, recorderr.ErrNotFound
		}
	}
	return result, nil
}

func (s *BrowserStore) BrowserRun(ctx context.Context, session, id string) (browsercontract.Run, error) {
	return transaction.ScanBrowser(s.Pool.QueryRowContext(ctx, `
		SELECT `+transaction.BrowserFields+` FROM active_browser_runs AS browser_runs WHERE session_id=?1 AND browser_run_id=?2
			AND EXISTS (SELECT 1 FROM active_sessions a WHERE a.session_id=browser_runs.session_id AND a.archived_at IS NULL)`, session, id))
}

// BrowserChatCompletion is read once per completed assignment. A zero time
// means the work does not originate from an interactive chat.
func (s *BrowserStore) BrowserChatCompletion(ctx context.Context, session, work string) (time.Time, error) {
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return time.Time{}, err
	}
	defer tx.Rollback()
	_, foreground, err := transaction.BrowserChat(ctx, tx, session, work)
	if err != nil || !foreground {
		return time.Time{}, err
	}
	var ended time.Time
	err = tx.QueryRowContext(ctx, "SELECT terminalized_at FROM active_work_items WHERE session_id=?1 AND work_id=?2", session, work).Scan(common.TimeInto(&ended))
	return ended, err
}

func (s *BrowserStore) CreateBrowserRun(ctx context.Context, run browsercontract.Run) (browsercontract.Run, error) {
	if run.Runtime == "" {
		run.Runtime = "cloud"
	}
	var result browsercontract.Run
	err := s.Write(ctx, func(tx *common.Tx) error {
		var err error
		if s.Restarting.Load() {
			return recorderr.ErrConflict
		}
		result, err = transaction.ScanBrowser(tx.QueryRowContext(ctx, `
			INSERT INTO browser_runs (
				session_id,browser_run_id,work_id,status,controller,title,expires_at,runtime_kind,installation_id
			)
			SELECT p.session_id,?2,NULLIF(?3,''),?4,?5,?6,?7,?8,NULLIF(?9,'')
			FROM active_session_settings p JOIN active_sessions a USING(session_id)
			WHERE p.session_id=?1 AND a.archived_at IS NULL
				AND (?3='' OR EXISTS (SELECT 1 FROM active_work_items w WHERE w.work_id=?3 AND w.session_id=?1))
			ON CONFLICT DO NOTHING RETURNING `+transaction.BrowserFields,
			run.SessionID, run.ID, run.WorkID, run.Status, run.Controller, run.Title, common.TimeBind(run.ExpiresAt), run.Runtime, run.DeviceID))
		if errors.Is(err, recorderr.ErrNotFound) {
			var present bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_browser_runs b JOIN active_sessions a USING(session_id)
				WHERE b.session_id=?1 AND b.browser_run_id=?2 AND a.archived_at IS NULL)`, run.SessionID, run.ID).Scan(&present); err != nil {
				return err
			}
			if present {
				return recorderr.ErrConflict
			}
		}
		if err != nil {
			return err
		}
		return transaction.AppendBrowserUpdate(ctx, tx, result)
	})
	return result, err
}

func (s *BrowserStore) UpdateBrowserRun(ctx context.Context, run browsercontract.Run) (browsercontract.Run, error) {
	var result browsercontract.Run
	err := s.Write(ctx, func(tx *common.Tx) error {
		previous, err := transaction.ScanBrowser(tx.QueryRowContext(ctx, `SELECT `+transaction.BrowserFields+` FROM active_browser_runs AS browser_runs
			WHERE session_id=?1 AND browser_run_id=?2 AND revision=?3`, run.SessionID, run.ID, run.Revision))
		if errors.Is(err, recorderr.ErrNotFound) {
			return recorderr.ErrConflict
		}
		if err != nil {
			return err
		}
		result, err = transaction.ScanBrowser(tx.QueryRowContext(ctx, `
			UPDATE browser_runs SET status=?3,controller=?4,title=?5,url=?6,reason=?7,
				revision=revision+1,updated_at=utc_now()
			WHERE session_id=?1 AND browser_run_id=?2 AND revision=?8 RETURNING `+transaction.BrowserFields,
			run.SessionID, run.ID, run.Status, run.Controller, run.Title, run.URL, run.Reason, run.Revision))
		if errors.Is(err, recorderr.ErrNotFound) {
			return recorderr.ErrConflict
		}
		if err != nil {
			return err
		}
		result, err = continueReturnedBrowser(ctx, tx, previous, result)
		if err != nil {
			return err
		}
		if err := transaction.QueueActivity(ctx, tx, result.WorkID); err != nil {
			return err
		}
		if previous.Status == browsercontract.Starting && result.Status == browsercontract.Ready {
			return transaction.AnnounceBrowserWindow(ctx, tx, result)
		}
		if previous.Status == result.Status && previous.Controller == result.Controller && previous.Title == result.Title &&
			previous.URL == result.URL && previous.Reason == result.Reason {
			return nil
		}
		return transaction.AppendBrowserUpdate(ctx, tx, result)
	})
	return result, err
}

func (s *BrowserStore) InterruptBrowserRuns(ctx context.Context) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			UPDATE browser_runs SET status='interrupted',controller='none',reason='daemon_restarted',
				revision=revision+1,updated_at=utc_now()
			WHERE status IN ('starting','ready','waiting_for_user') RETURNING `+transaction.BrowserFields)
		if err != nil {
			return err
		}
		runs, err := common.CollectRows(rows, func(row common.Scanner) (browsercontract.Run, error) {
			return transaction.ScanBrowser(row)
		})
		if err != nil {
			return err
		}
		for _, run := range runs {
			if err := transaction.AppendBrowserUpdate(ctx, tx, run); err != nil {
				return err
			}
		}
		return nil
	})
}

// ParkBrowserWork releases the specialist's worker while its window is under
// user control. Claim can resume the same work once that window leaves waiting.
func (s *BrowserStore) ParkBrowserWork(ctx context.Context, work workdata.Work) (bool, error) {
	var parked bool
	err := s.Write(ctx, func(tx *common.Tx) error {
		saved, _, err := transaction.LeasedDelegationWork(ctx, tx, work)
		if err != nil {
			return err
		}
		if saved.DelegationRole != workdata.DelegationBrowser {
			return recorderr.ErrInvalid
		}
		result, err := tx.ExecContext(ctx, `UPDATE work_items SET phase=?3,lease_owner_id=NULL,updated_at=utc_now()
 WHERE work_id=?1 AND EXISTS(SELECT 1 FROM active_browser_runs b WHERE b.work_id=?1 AND b.session_id=?2 AND b.expires_at>utc_now() AND (b.status='waiting_for_user' OR (b.status='ready' AND b.controller='user')))`, work.ID, work.SessionID, transaction.BrowserWaitPhase)
		if err != nil {
			return err
		}
		parked = common.Affected(result) > 0
		if parked {
			_, err = tx.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=NULL WHERE work_id=?1`, work.ID)
		}
		return err
	})
	return parked, err
}
