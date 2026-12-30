package transaction

import (
	"context"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
)

func SessionIsDeleted(ctx context.Context, tx *common.Tx, id string) (bool, error) {
	var deleted bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sessions WHERE deleted_at IS NOT NULL AND session_id=?1)`, id).Scan(&deleted)
	return deleted, err
}
