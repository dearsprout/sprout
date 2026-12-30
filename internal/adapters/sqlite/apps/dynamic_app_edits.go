package apps

import (
	"context"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func requireDynamicEditWork(ctx context.Context, tx *common.Tx, work workdata.Work) error {
	if err := requireDynamicAppForegroundWork(ctx, tx, work); err != nil {
		return err
	}
	var allowed bool
	if err := tx.QueryRowContext(ctx, `SELECT is_primary OR kind='side_chat' FROM active_session_settings
		WHERE session_id=?1`, work.SessionID).Scan(&allowed); err != nil {
		return transaction.Missing(err)
	}
	if !allowed {
		return recorderr.ErrInvalid
	}
	return nil
}

func requireDynamicEditVersion(ctx context.Context, tx *common.Tx, id, baseVersion string) error {
	var current string
	if err := tx.QueryRowContext(ctx, `SELECT d.publication_id`+openDynamicApp, id).Scan(&current); err != nil {
		return transaction.Missing(err)
	}
	if current != baseVersion {
		return dynamicdata.ErrPublicationChanged
	}
	return nil
}

func syncDynamicEditTitle(ctx context.Context, tx *common.Tx, id, title string) error {
	tag, err := tx.ExecContext(ctx, `UPDATE session_settings SET title=?2 WHERE session_id=?1 AND title<>?2
		AND NOT EXISTS (SELECT 1 FROM session_inventory_events WHERE session_id=?1 AND operation='renamed')`, id, title)
	if err != nil || common.Affected(tag) == 0 {
		return err
	}
	return transaction.AppendSessionEvent(ctx, tx, chatdata.Session{ID: id, Kind: chatdata.SessionApp}, "titled")
}
