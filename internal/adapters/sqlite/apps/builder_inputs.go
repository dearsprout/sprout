package apps

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *AppsStore) AppBuildReceipt(ctx context.Context, w workdata.Work, id string) (appsdata.BuildReceipt, bool, error) {
	return buildReceipt(ctx, s.Pool, w, id)
}

func buildReceipt(ctx context.Context, db common.RunReader, w workdata.Work, id string) (appsdata.BuildReceipt, bool, error) {
	var accepted bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM work_records b JOIN active_work_items w USING(work_id)
 WHERE w.work_id=?1 AND w.session_id=?2 AND w.metadata_json->>'delegationRecipientId'=?3 AND b.domain=?4 AND b.payload_json->>'id'=?1)`, id, w.SessionID, w.ID, builderRole).Scan(&accepted)
	if !accepted || err != nil {
		return appsdata.BuildReceipt{}, false, err
	}
	return appsdata.BuildReceipt{ID: id, Accepted: true}, true, nil
}

// A matching target is a pointer, never an instruction to mutate the draft.
// Active editors also exclude other sessions and explicit fresh edits.
func existingBuild(ctx context.Context, tx *common.Tx, w workdata.Work, brief appsdata.Brief) (appsdata.BuildReceipt, bool, error) {
	var id, session, state string
	var closing, waiting, published, upgrading bool
	err := tx.QueryRowContext(ctx, `SELECT b.payload_json->>'id', w.session_id,w.status,
 coalesce(c.cursor_json->>'Completed',0), b.payload_json->>'question' IS NOT NULL AND b.payload_json->>'answer' IS NULL,
 b.payload_json->>'published' IS NOT NULL, coalesce(b.payload_json->>'$.brief.upgrade_to_dynamic',0)
 FROM active_work_items w JOIN work_records b USING(work_id)
 LEFT JOIN run_cursors c ON c.run_id=w.work_id
 WHERE w.kind='subagent' AND b.domain=?1
 AND ((?2<>'' AND coalesce(b.payload_json->>'$.brief.app_id',b.payload_json->>'id')=?2
 AND (w.session_id=?3 OR w.status IN ('queued','running'))) OR
 (?2='' AND w.session_id=?3 AND b.payload_json->>'$.brief.app_id' IS NULL AND b.payload_json->>'$.brief.title'=?4))
 AND NOT EXISTS(SELECT 1 FROM active_work_items n WHERE n.session_id=w.session_id AND n.metadata_json->>'previousRunId'=w.work_id)
 ORDER BY w.status IN ('queued','running') DESC, (b.payload_json->>'question' IS NOT NULL AND b.payload_json->>'answer' IS NULL) DESC, w.created_at DESC,w.rowid DESC LIMIT 1`, builderRole, brief.AppID, w.SessionID, brief.Title).Scan(&id, &session, &state, &closing, &waiting, &published, &upgrading)
	if errors.Is(err, sql.ErrNoRows) {
		return appsdata.BuildReceipt{}, false, nil
	}
	if err != nil {
		return appsdata.BuildReceipt{}, false, err
	}
	if session != w.SessionID {
		return appsdata.BuildReceipt{}, false, fmt.Errorf("%w: 该应用正在其他会话中搭建，本次未执行。", recorderr.ErrInvalid)
	}
	live := state == "queued" || state == "running"
	if brief.UpgradeToDynamic && !upgrading {
		if live {
			return appsdata.BuildReceipt{}, false, fmt.Errorf("%w: 原空间还有搭建任务，请在任务结束后再升级。", recorderr.ErrInvalid)
		}
		return appsdata.BuildReceipt{}, false, nil
	}
	if (!live && (published || state == "completed" && !waiting)) || (brief.ForceNew && (!live || brief.AppID == "")) {
		return appsdata.BuildReceipt{}, false, nil
	}
	msg := "未新建。请用 subagent.send 向原任务补充要求或继续。"
	if brief.AppID == "" || !live {
		msg += " 用户明确要另做时，可传 force_new=true 新建。"
	}
	if live && (closing || published) {
		msg = "已进入发布或收尾阶段，本次未执行。请等结束后再编辑。"
	} else if waiting && !live {
		state = "needs_input"
	}
	return appsdata.BuildReceipt{ID: id, State: state, Message: msg}, true, nil
}

// Inbox writers never overwrite a plan or race a tool saving its results.
// Apply all pending changes at the next runner boundary, under the child lease.
func (s *AppsStore) ReceiveAppBuildInputs(ctx context.Context, w workdata.Work, b appsdata.Build) (appsdata.Build, error) {
	before := b
	b, err := transaction.PendingBuildInputs(ctx, s.Pool, w.ID, b)
	if err != nil || b.InputSeq == before.InputSeq {
		return b, err
	}
	err = s.Write(ctx, func(tx *common.Tx) error {
		if err := checkBuild(ctx, tx, w, before, false); err != nil {
			return err
		}
		return transaction.StoreDomain(ctx, tx, w.ID, builderRole, b)
	})
	return b, err
}
