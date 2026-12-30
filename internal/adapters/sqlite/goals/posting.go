package goals

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	data "github.com/dearsprout/sprout/internal/features/goals/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func applyPosting(ctx context.Context, tx *common.Tx, w workdata.Work, l data.Ledger, op data.Posting) error {
	g := op.After
	sid := w.SessionID
	if err := op.ValidateForSession(sid); err != nil {
		return err
	}
	withdrawn, err := common.ScanScalar[bool](tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM goals WHERE session_id=? AND goal_id=? AND deleted_at IS NOT NULL)`, sid, g.ID))
	if err != nil || withdrawn {
		return err
	}
	if op.Before.Revision == 0 {
		var claimed bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_goals WHERE session_id=? AND
 (tracking_key=? OR (source='user_goal' AND trim(title)=trim(?) COLLATE NOCASE)))`, sid, g.TrackingKey, g.Title).Scan(&claimed); err != nil {
			return err
		}
		if claimed {
			return recorderr.ErrConflict
		}
		_, err := transaction.CreateGoalInTx(ctx, tx, sid, data.Creation{Body: g.Body, Metadata: data.Metadata{Title: &g.Title, Summary: &g.Summary}, FollowUpAt: g.FollowUpAt}, g.Source, g.TrackingKey)
		if err != nil {
			return err
		}
	} else {
		history, err := recent(ctx, tx, sid, g.ID)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(history, op.Before.Recent) {
			return recorderr.ErrConflict
		}
	}
	before, err := transaction.ScanGoal(tx.QueryRowContext(ctx, transaction.GoalByID, sid, g.ID))
	if err != nil {
		return err
	}
	if before.Source != g.Source || before.Revision != max(op.Before.Revision, 1) || before.TrackingKey != g.TrackingKey {
		return recorderr.ErrConflict
	}
	g = op.Reconcile(before)
	if op.Reviewed {
		if _, err := tx.ExecContext(ctx, `UPDATE goals SET reviewed_at=? WHERE session_id=? AND goal_id=?`, common.TimeBind(l.ObservedAt), sid, g.ID); err != nil {
			return err
		}
	}
	if op.Unchanged(before, g) {
		return nil
	}
	at := time.Now().UTC()
	for idx, a := range op.Activities {
		raw, err := json.Marshal(a.Evidence)
		if err != nil {
			return err
		}
		digest := fmt.Sprintf("%x", sha256.Sum256(raw))
		res, err := tx.ExecContext(ctx, `INSERT INTO goal_evidence_records(session_id,goal_id,evidence_sha256,source_revision,evidence_json,work_id)
 VALUES(?,?,?,?,?,?) ON CONFLICT DO NOTHING`, sid, g.ID, digest, before.Revision, string(raw), w.ID)
		if err != nil {
			return err
		}
		if common.Affected(res) != 1 {
			return recorderr.ErrConflict
		}
		id := "entry-" + digest[:32]
		if _, err := tx.ExecContext(ctx, `INSERT INTO goal_entries(session_id,goal_id,entry_id,body,created_at) VALUES(?,?,?,?,?)`, sid, g.ID, id, a.Body, common.TimeBind(at.Add(time.Duration(idx)*time.Microsecond))); err != nil {
			return err
		}
		if err := transaction.AppendGoalUpdate(ctx, tx, sid, g.ID, "progress_added", id); err != nil {
			return err
		}
	}
	after, err := transaction.ScanGoal(tx.QueryRowContext(ctx, `UPDATE goals SET summary=?,status=?,attention_kind=?,next_due_at=?,follow_up_at=?,revision=revision+1,updated_at=utc_now()
 WHERE session_id=? AND goal_id=? AND revision=? RETURNING `+transaction.GoalColumns, g.Summary, g.Status, g.AttentionKind, common.TimeBind(g.NextDueAt), common.TimeBind(g.FollowUpAt), sid, g.ID, before.Revision))
	if err != nil {
		return err
	}
	if err := transaction.RecordGoalTransition(ctx, tx, sid, before, after, data.BookkeepingKind, w.ID); err != nil {
		return err
	}
	return transaction.AppendGoalUpdate(ctx, tx, sid, g.ID, "updated", "")
}
