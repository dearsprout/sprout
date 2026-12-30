package chat

import (
	"context"
	"database/sql"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *ChatStore) PrimarySession(ctx context.Context) (chatdata.Session, error) {
	session, err := transaction.ScanSession(s.Pool.QueryRowContext(ctx, transaction.PrimarySessionQuery))
	return session, transaction.Missing(err)
}

// EnsurePrimarySession atomically creates the primary conversation once. Existing
// conversations are never selected or reclassified as part of initialization.
func (s *ChatStore) EnsurePrimarySession(ctx context.Context) (chatdata.Session, error) {
	var result chatdata.Session
	err := s.Write(ctx, func(tx *common.Tx) error {
		current, err := transaction.ScanSession(tx.QueryRowContext(ctx, transaction.PrimarySessionQuery))
		if err == nil {
			if current.Archived || current.Kind != chatdata.SessionChat {
				return recorderr.ErrConflict
			}
			result = current
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		session, _, err := transaction.CreateSession(ctx, tx, chatdata.SessionInput{ID: recorderr.NewID(), Title: "主聊天", Kind: chatdata.SessionChat})
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE session_settings SET is_primary=true WHERE session_id=?1`, session.ID); err != nil {
			return err
		}
		result, err = transaction.ScanSession(tx.QueryRowContext(ctx, transaction.PrimarySessionQuery))
		if err != nil {
			return err
		}
		return transaction.AppendSessionEvent(ctx, tx, result, "created")
	})
	return result, err
}
