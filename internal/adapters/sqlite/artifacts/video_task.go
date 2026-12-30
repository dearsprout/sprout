package artifacts

import (
	"context"
	"database/sql"
	"errors"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func (s *ArtifactsStore) SaveVideoTask(ctx context.Context, w workdata.Work, key, path, signature, id string) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, w); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO work_records(work_id,domain,payload_json) VALUES(?,?,json_object('path',?,'signature',?,'task_id',?))`, w.ID, "video/"+key, path, signature, id)
		return err
	})
}
func (s *ArtifactsStore) VideoTask(ctx context.Context, w workdata.Work, key string) (path, signature, id string, err error) {
	err = s.Pool.QueryRowContext(ctx, `SELECT payload_json->>'path',payload_json->>'signature',payload_json->>'task_id' FROM work_records JOIN active_work_items USING(work_id) WHERE work_id=? AND session_id=? AND domain=?`, w.ID, w.SessionID, "video/"+key).Scan(&path, &signature, &id)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return
}
