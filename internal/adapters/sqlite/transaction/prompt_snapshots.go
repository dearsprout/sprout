package transaction

import (
	"context"
	"encoding/json"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
)

func BindSnapshot(ctx context.Context, tx *common.Tx, id string, candidate json.RawMessage) error {
	revision, err := common.StoreSnapshot(ctx, tx, candidate)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE work_items SET snapshot_id=?2 WHERE work_id=?1 AND snapshot_id IS NULL`, id, revision); err != nil {
		return err
	}
	return nil
}
