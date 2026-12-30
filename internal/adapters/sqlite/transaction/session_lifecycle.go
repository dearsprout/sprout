package transaction

import (
	"context"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
)

func AppendSessionEvent(ctx context.Context, tx *common.Tx, session chatdata.Session, operation string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO session_inventory_events(session_id,kind,operation) VALUES(?1,?2,?3)`,
		session.ID, session.Kind, operation)
	return err
}
