package ideas

import (
	"context"
	"database/sql"
	"errors"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
)

func (s *IdeasStore) ConnectorResearchOwner(ctx context.Context) (transaction.ConnectorResearchOwner, error) {
	var o transaction.ConnectorResearchOwner
	err := s.Pool.QueryRowContext(ctx, transaction.ConnectorResearchOwnerSQL).Scan(&o.SessionID, &o.Epoch)
	if errors.Is(err, sql.ErrNoRows) {
		return transaction.ConnectorResearchOwner{}, nil
	}
	return o, err
}
