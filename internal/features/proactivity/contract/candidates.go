package contract

import (
	"context"

	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
)

type MaintenanceRow struct {
	Candidate  IdeaMaintenanceCandidate
	Original   *LocalResearch
	Capability *CapabilityResearch
	Public     []PublicSource
	Connectors []ConnectorSource
	Context    *ideasdata.ContextEvidence
}

type MaintenanceChecks interface {
	Skills(context.Context, *CapabilityResearch) error
	Connectors(context.Context, []ConnectorSource) (bool, error)
	Maintenance(context.Context, *LocalResearch) (*LocalResearch, bool, error)
}
