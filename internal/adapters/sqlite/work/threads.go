package work

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/runtime/agent"
)

func (s *WorkStore) TryThread(runtime, key string) (func(), bool) {
	k := [2]string{runtime, key}
	if _, busy := s.threads.LoadOrStore(k, true); busy {
		return nil, false
	}
	return func() { s.threads.Delete(k) }, true
}

func (s *WorkStore) LookupThread(ctx context.Context, runtime, key string) (agent.ThreadRecord, error) {
	var r agent.ThreadRecord
	err := s.Pool.QueryRowContext(ctx, `SELECT t.thread_id,t.model_id,t.run_id,coalesce(t.checkpoint_json,'{}'),
 coalesce(w.status IN ('running','queued'),0),coalesce(w.status<>'completed',1)
 FROM external_threads t LEFT JOIN active_work_items w ON w.work_id=t.run_id
 WHERE t.runtime_id=? AND t.session_id=? AND t.is_bound=1`, runtime, key).Scan(&r.ID, &r.Model, &r.Owner, common.JsonInto(&r.Position), &r.Busy, &r.Failed)
	if errors.Is(err, sql.ErrNoRows) {
		return r, nil
	}
	return r, err
}

type RetiredThread struct{ Runtime, Model, ID string }

func (s *WorkStore) RetiredThreads(ctx context.Context, before time.Time) ([]RetiredThread, error) {
	rows, err := s.Pool.QueryContext(ctx, `SELECT t.runtime_id,t.model_id,t.thread_id FROM external_threads t
 LEFT JOIN run_cursors r ON r.run_id=t.run_id LEFT JOIN active_work_items w ON w.work_id=r.work_id
 WHERE t.is_bound=0 AND (t.session_id IS NULL OR (t.updated_at<=?1 AND
 (w.work_id IS NULL OR (w.status IN ('completed','failed','cancelled') AND w.updated_at<=?1))))
 ORDER BY t.session_id IS NOT NULL,t.updated_at LIMIT 100`, common.TimeBind(before))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return common.CollectRows(rows, func(row common.Scanner) (RetiredThread, error) {
		var v RetiredThread
		err := row.Scan(&v.Runtime, &v.Model, &v.ID)
		return v, err
	})
}
func (s *WorkStore) ForgetThread(ctx context.Context, runtime, model, id string) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM external_threads WHERE runtime_id=? AND model_id=? AND thread_id=? AND is_bound=0`, runtime, model, id)
		return err
	})
}
