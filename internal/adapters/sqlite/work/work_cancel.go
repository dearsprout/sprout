package work

import (
	"context"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	delegationdata "github.com/dearsprout/sprout/internal/features/delegation/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *WorkStore) CancelWork(ctx context.Context, id string) error {
	return s.Write(ctx, func(tx *common.Tx) error { return transaction.CancelWork(ctx, tx, id) })
}

func (s *WorkStore) CancelDelegatedWork(ctx context.Context, caller workdata.Work, id string, owns delegationdata.Ownership) error {
	if owns == nil {
		return recorderr.ErrInvalid
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		parent, _, err := transaction.LeasedDelegationWork(ctx, tx, caller)
		if err != nil {
			return err
		}
		child, err := latestDelegation(ctx, tx, parent.SessionID, id)
		if err != nil {
			return transaction.Missing(err)
		}
		if err := owns(parent, child); err != nil {
			return err
		}
		return transaction.CancelWork(ctx, tx, child.ID)
	})
}
