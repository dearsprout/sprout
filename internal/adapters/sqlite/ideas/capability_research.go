package ideas

import (
	"context"
	"database/sql"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

func (s *IdeasStore) SetCapabilityResearchValidator(check func(context.Context, []skills.ResearchUse, map[string]skills.Policy) error) {
	s.ContextMu.Lock()
	defer s.ContextMu.Unlock()
	s.CapabilityValidator = check
}

func (s *IdeasStore) CapabilityResearchCurrent(ctx context.Context, sessionID string, research *proactivitydata.CapabilityResearch) error {
	return s.Transaction(ctx, &sql.TxOptions{ReadOnly: true}, func(tx *common.Tx) error {
		return transaction.TransactionCapabilityResearchCurrent(ctx, tx, sessionID, research)
	})
}
