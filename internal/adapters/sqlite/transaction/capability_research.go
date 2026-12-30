package transaction

import (
	"context"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// This must run on the committing transaction. Policy writes share the writer
// lock, and the catalog rechecks local main instructions and explicitly read
// bounded text resources, never I/O
// to an account or external service. Filesystem replacement is checked here but
// is not claimed to be atomically locked with SQLite.
func TransactionCapabilityResearchCurrent(ctx context.Context, tx *common.Tx, sessionID string, research *proactivitydata.CapabilityResearch) error {
	if research == nil {
		return nil
	}
	if !research.Valid(sessionID) || research.Status != "complete" {
		return recorderr.ErrConflict
	}
	if len(research.Uses) == 0 {
		return nil
	}
	t := common.TransactionMetadata(tx)
	if t == nil || t.CapabilityValidator == nil {
		return skills.ErrUnavailable
	}
	ids := make([]string, 0, len(research.Uses))
	for _, use := range research.Uses {
		ids = append(ids, use.ID)
	}
	rows, err := tx.QueryContext(ctx, "SELECT skill_id,"+SkillPolicyColumns+" FROM skill_policies WHERE skill_id IN (SELECT value FROM json_each(?1))", common.JsonArray(ids))
	if err != nil {
		return err
	}
	policies := map[string]skills.Policy{}
	for rows.Next() {
		var id string
		var p skills.Policy
		if err = rows.Scan(&id, &p.Enabled, &p.GrantVersion, common.JsonInto(&p.Grants), &p.Revision); err != nil {
			rows.Close()
			return err
		}
		policies[id] = p
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	return t.CapabilityValidator(ctx, research.Uses, policies)
}
