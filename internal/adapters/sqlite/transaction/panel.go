package transaction

import (
	"context"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
)

// PanelSeq must run in the same read transaction as the page it describes.
func PanelSeq(ctx context.Context, tx *common.Tx) (int64, error) {
	return common.ScanScalar[int64](tx.QueryRowContext(ctx, "SELECT coalesce(max(event_seq),0) FROM active_activity_events"))
}
