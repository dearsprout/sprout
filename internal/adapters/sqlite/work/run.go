package work

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

func Fence(ctx context.Context, tx *common.Tx, l job.Lease, id string) error {
	if id == "" || l.JobID == "" || (l.JobID != id && !strings.HasPrefix(id, l.JobID+"/")) {
		return job.ErrLease
	}
	_, err := transaction.AssertLease(ctx, tx, workdata.Work{Submission: workdata.Submission{ID: l.JobID}, Work: job.Work[workdata.Resume]{Owner: l.Owner, Generation: l.Generation}})
	return err
}

func (s *WorkStore) Commit(ctx context.Context, l job.Lease, id string, items []agent.Item, cp agent.Checkpoint) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		if err := Fence(ctx, tx, l, id); err != nil {
			return err
		}
		if id != l.JobID {
			return common.CommitRun(ctx, tx, l.JobID, id, items, cp)
		}
		var raw json.RawMessage
		w, e := transaction.ScanWork(tx.QueryRowContext(ctx, transaction.WorkSelect+" WHERE w.work_id=?1", id), &raw)
		if e != nil {
			return e
		}
		if e = transaction.CheckNewActionWorkInput(ctx, tx, w, cp); e != nil {
			return e
		}
		if e = common.CommitRun(ctx, tx, id, id, items, cp); e != nil {
			return e
		}
		owner, e := transaction.AssertLease(ctx, tx, w)
		if e != nil {
			return e
		}
		return transaction.ProjectRun(ctx, tx, w, owner, cp, items)
	})
}

func (s *WorkStore) RunRuntime(ctx context.Context, id string) (string, bool, error) {
	var name string
	err := s.Pool.QueryRowContext(ctx, "SELECT COALESCE(cursor_json->>'$.Runtime','') FROM run_cursors WHERE run_id=?", id).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return name, err == nil, err
}

func (s *WorkStore) Load(ctx context.Context, id string) (agent.Checkpoint, []agent.Item, bool, error) {
	return common.LoadRun(ctx, s.Pool, id)
}

func (s *WorkStore) Since(ctx context.Context, id string, after int64) ([]agent.Item, error) {
	return common.ReadItems(ctx, s.Pool, "SELECT item_json FROM run_items WHERE run_id=? AND item_seq>? ORDER BY item_seq", id, after)
}

func ActionBinding(a tool.Action) string {
	c := a.Call
	c.Arguments = a.OriginalArguments
	return Binding(c)
}

func Binding(c tool.Call) string {
	return common.CallBinding(c)
}
