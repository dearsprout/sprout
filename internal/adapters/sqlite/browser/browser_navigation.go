package browser

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	browser "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

// One read snapshot, with no approval side effects and no cached grants. The
// browser's CDP reader calls this without waiting on a model or UI decision.
func (s *BrowserStore) ReadNavigationAuthority(ctx context.Context, session, work, window, origin string) (permissions.Facts, bool, error) {
	if origin == "" || permissions.Origin(origin) != origin {
		return permissions.Facts{}, false, browser.ErrBlocked
	}
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return permissions.Facts{}, false, err
	}
	defer tx.Rollback()
	var f permissions.Facts
	var owned bool
	err = tx.QueryRowContext(ctx, `SELECT revision,level,connectors,websites,
		EXISTS(SELECT 1 FROM active_browser_runs WHERE session_id=?1 AND work_id=?2 AND browser_run_id=?3 AND status IN ('starting','ready'))
		FROM permission_policy WHERE singleton`, session, work, window).Scan(
		&f.PolicyRevision, &f.Defaults.Level, &f.Defaults.Connectors, &f.Defaults.Websites, &owned)
	if err != nil {
		return f, false, err
	}
	unattended := true
	if owned {
		// Read only the work metadata. A redirect never needs the run history.
		var cursor json.RawMessage
		saved, err := transaction.ScanWork(tx.QueryRowContext(ctx, transaction.WorkSelect+" WHERE w.work_id=?1 AND w.session_id=?2", work, session), &cursor)
		if err != nil {
			return f, false, err
		}
		unattended = saved.ApprovalSubject().Unattended
		if !unattended {
			f.VoiceCallID, err = transaction.ActiveVoiceCall(ctx, tx, s.VoiceActive, session, work)
			if err != nil {
				return f, false, err
			}
		}
	}
	if err := transaction.ReadWebsiteFacts(ctx, tx, session, work, origin, window, unattended, &f, s.WebsiteMatcher); err != nil {
		return f, false, err
	}
	if f.Defaults.Level == permissions.LevelFull || f.VoiceCallID != "" {
		var invalid bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_approvals WHERE work_id=? AND origin=? AND category='websites'
			AND NOT is_superseded_by_work_input AND (status IN ('expired','revoked') OR (status='denied' AND ?)))`,
			work, origin, !f.Defaults.Level.IgnoresOverrides()).Scan(&invalid)
		if err != nil || invalid {
			return f, false, err
		}
	}
	return f, owned, tx.Commit()
}
