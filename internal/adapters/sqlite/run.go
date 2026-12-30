package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	workstore "github.com/dearsprout/sprout/internal/adapters/sqlite/work"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type RunInbox struct{ Store *Store }

func (i RunInbox) Since(ctx context.Context, id string, after int64) ([]agent.Item, int64, error) {
	items, err := common.ReadItems(ctx, i.Store.Pool, "SELECT item_json FROM run_inputs WHERE work_id=? AND input_seq>? ORDER BY input_seq", id, after)
	return items, after + int64(len(items)), err
}

func (i RunInbox) Append(ctx context.Context, id string, v agent.Item) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return i.Store.Write(ctx, func(tx *common.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO run_inputs SELECT ?1,COALESCE(max(input_seq),0)+1,?2 FROM run_inputs WHERE work_id=?1", id, string(raw))
		return err
	})
}

type Receipts struct{ Store *Store }

func (r Receipts) Lookup(ctx context.Context, c tool.Call) (tool.Result, bool, error) {
	var result tool.Result
	var raw sql.NullString
	var key string
	var replay bool
	// Only settled work can point into its journal. After journal retention
	// the structural receipt still prevents a second dispatch.
	err := r.Store.Pool.QueryRowContext(ctx, `SELECT a.call_binding_sha256,a.is_replayable,
 CASE WHEN i.item_seq IS NULL THEN a.result_json ELSE json_set(a.result_json,'$.Text',i.item_json->>'$.Message.Parts[0].ToolResult.Content[0].Text') END
 FROM run_call_receipts a LEFT JOIN run_items i ON i.run_id=a.run_id AND i.item_seq=a.result_json->>'TextSeq'
 WHERE a.run_id=? AND a.step_seq=? AND a.call_id=?`, c.RunID, c.Step, c.ID).Scan(&key, &replay, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return result, false, nil
	}
	if err != nil {
		return result, false, err
	}
	if key != workstore.Binding(c) {
		return result, false, recorderr.ErrInvalid
	}
	if raw.Valid {
		err = json.Unmarshal([]byte(raw.String), &result)
		return result, true, err
	}
	if !replay {
		return result, false, tool.ErrUncertain
	}
	return result, false, nil
}

func (r Receipts) Begin(ctx context.Context, a tool.Action) error {
	return r.Store.Write(ctx, func(tx *common.Tx) error {
		if err := workstore.Fence(ctx, tx, a.Lease, a.RunID); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO run_call_receipts VALUES(?,?,?,?,?,?,NULL)
 ON CONFLICT(run_id,step_seq,call_id) DO UPDATE SET generation=excluded.generation
 WHERE is_replayable AND excluded.is_replayable AND call_binding_sha256=excluded.call_binding_sha256 AND result_json IS NULL`, a.RunID, a.Step, a.ID, workstore.ActionBinding(a), a.Lease.Generation, a.Annotations.ReadOnly || a.Annotations.Idempotent)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return tool.ErrUncertain
		}
		return nil
	})
}

func (r Receipts) Finish(ctx context.Context, a tool.Action, v tool.Result) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return r.Store.Write(ctx, func(tx *common.Tx) error {
		if err := workstore.Fence(ctx, tx, a.Lease, a.RunID); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE run_call_receipts SET result_json=? WHERE run_id=? AND step_seq=? AND call_id=? AND generation=? AND call_binding_sha256=? AND result_json IS NULL`, string(raw), a.RunID, a.Step, a.ID, a.Lease.Generation, workstore.ActionBinding(a))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return job.ErrLease
		}
		return nil
	})
}
