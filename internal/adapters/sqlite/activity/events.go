package activity

import (
	"context"
	"encoding/json"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
)

const panelEvents = `SELECT e.event_seq,e.payload_json,coalesce(e.session_id,''),coalesce(p.title,''),coalesce(p.kind,'')
 FROM active_activity_events e LEFT JOIN active_session_settings p ON p.session_id=e.session_id
 WHERE e.event_seq>?1 ORDER BY e.event_seq LIMIT 128`

func (s *ActivityStore) ActivityEvents(ctx context.Context, after int64) ([]activitydata.Update, error) {
	if err := s.notifyExpiredApprovals(ctx); err != nil {
		return nil, err
	}
	var out []activitydata.Update
	err := s.activityRead(ctx, func(tx *common.Tx) error {
		if after > 0 {
			// Session deletion can leave gaps before the deletion notification.
			head, err := transaction.PanelSeq(ctx, tx)
			if err != nil {
				return err
			}
			if after > head {
				return activitydata.ErrRefresh
			}
		}
		rows, err := tx.QueryContext(ctx, panelEvents, after)
		if err != nil {
			return err
		}
		out, err = common.CollectRows(rows, func(row common.Scanner) (activitydata.Update, error) {
			var u activitydata.Update
			var raw []byte
			var seq int64
			var owner, title, kind string
			if err := row.Scan(&seq, &raw, &owner, &title, &kind); err != nil {
				return u, err
			}
			if err := json.Unmarshal(raw, &u); err != nil {
				return u, err
			}
			u.Seq = seq
			if owner != "" {
				u.SessionID = owner
			}
			if u.Delta != nil {
				u.Kind = "activity.updated"
			}
			if u.Delta != nil || u.Kind == "session.renamed" {
				u.SessionTitle, u.SessionKind = title, kind
			}
			return u, nil
		})
		return err
	})
	return out, err
}

// The list can show expiry before a worker resumes the parked call. Publish
// that clock transition even when the scheduler is idle, without changing any
// approval, decision or lease. Concurrent streams recheck under the writer lock.
const approvalExpiry = `CASE WHEN status='pending' THEN expires_at ELSE dispatch_expires_at END`
const unreportedApprovals = ` FROM active_approvals a
 WHERE status IN ('pending','approved')
 AND NOT EXISTS(SELECT 1 FROM active_activity_events e WHERE e.expired_approval_id=a.approval_id)`

const dueApprovals = unreportedApprovals + " AND (" + approvalExpiry + ")<=utc_now()"

func (s *ActivityStore) NextActivityExpiry(ctx context.Context) (time.Time, error) {
	var at common.Time
	err := s.Pool.QueryRowContext(ctx, "SELECT min("+approvalExpiry+")"+unreportedApprovals).Scan(&at)
	return at.Time, err
}

func (s *ActivityStore) notifyExpiredApprovals(ctx context.Context) error {
	var due bool
	if err := s.Pool.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1"+dueApprovals+")").Scan(&due); err != nil || !due {
		return err
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO activity_events(session_id,payload_json,expired_approval_id)
  SELECT session_id,json_object('kind','approval.updated','approval_id',approval_id),approval_id`+dueApprovals)
		return err
	})
}
