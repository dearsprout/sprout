package work

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	record "github.com/dearsprout/sprout/internal/shared/record"
)

func checkBuilderInput(ctx context.Context, tx *common.Tx, parent, child workdata.Work) error {
	if !parent.InteractiveChat() || child.DelegationDepth != 1 {
		return record.ErrNotFound
	}
	var closing, published, editable bool
	var app, base, kind string
	err := tx.QueryRowContext(ctx, `SELECT coalesce(c.cursor_json->>'Completed',0),b.payload_json->>'published' IS NOT NULL,
 coalesce(b.payload_json->>'$.brief.app_id',''),coalesce(b.payload_json->>'base',''),b.payload_json->>'$.brief.kind',p.is_primary OR p.kind='side_chat'
 FROM work_records b JOIN active_session_settings p ON p.session_id=?2
 JOIN active_sessions s ON s.session_id=p.session_id AND s.archived_at IS NULL
 LEFT JOIN run_cursors c ON c.run_id=b.work_id
 WHERE b.work_id=?1 AND b.domain='app_builder' AND b.payload_json->>'id'=?3`, child.ID, parent.SessionID, child.TaskID()).Scan(&closing, &published, &app, &base, &kind, &editable)
	if err != nil {
		return transaction.Missing(err)
	}
	if published {
		return fmt.Errorf("%w: 未执行。该搭建已发布，请用 app.build 填写 app_id 编辑已发布应用。", record.ErrInvalid)
	}
	live := child.State == "queued" || child.State == "running"
	if live && closing {
		return fmt.Errorf("%w: 已进入发布或收尾阶段，本次要求未追加。", record.ErrInvalid)
	}
	if app == "" {
		return nil
	}
	if !editable {
		return record.ErrInvalid
	}
	var busy bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM work_records b JOIN active_work_items w USING(work_id)
 WHERE b.domain='app_builder' AND w.work_id<>?1 AND w.status IN ('queued','running') AND b.payload_json->>'$.brief.app_id'=?2)`, child.ID, app).Scan(&busy); err != nil {
		return err
	}
	if busy {
		return fmt.Errorf("%w: 未执行。该应用有另一项编辑正在进行。", record.ErrInvalid)
	}
	if base != "" {
		var current string
		query := `SELECT publication_id FROM active_apps WHERE app_id=?1`
		if kind == "static" {
			query = `SELECT data_json->>'version' FROM active_session_resources WHERE session_id=?1 AND kind='` + transaction.StaticAppCurrent + `' AND resource_id='current'`
		}
		err := tx.QueryRowContext(ctx, query, app).Scan(&current)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if current != base {
			return fmt.Errorf("%w: 未执行。应用已换版或不可用，原编辑不能覆盖新版。请核对后用 app.build 和 force_new=true 从当前版本重新编辑。", record.ErrInvalid)
		}
	}
	return nil
}

func resumeBuilder(ctx context.Context, tx *common.Tx, child workdata.Work, in workdata.Submission) error {
	var b appsdata.Build
	if err := tx.QueryRowContext(ctx, `SELECT payload_json FROM work_records WHERE work_id=?1 AND domain='app_builder'`, child.ID).Scan(common.JsonInto(&b)); err != nil {
		return err
	}
	if child.State == "completed" && (b.Question == nil || b.Answer != "") {
		return fmt.Errorf("%w: 未执行。该搭建已结束，没有待回答的问题。", record.ErrInvalid)
	}
	// A cancellation can beat the next inbox checkpoint.
	b, err := transaction.PendingBuildInputs(ctx, tx, child.ID, b)
	if err != nil {
		return err
	}
	b.Resume(in.Text)
	return transaction.AdmitAppBuilder(ctx, tx, in, b)
}
