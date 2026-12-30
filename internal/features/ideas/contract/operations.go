package contract

import (
	"context"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"time"
)

// Operations defines the domain callbacks needed by persistence.
type Operations struct {
	Daily             func(ScheduleFacts, time.Time) job.Decision
	ResolveIcon       func(card Summary) string
	Build             func(id string, input ExecuteInput) (Plan, error)
	Capabilities      func() []Capability
	CheckReview       func(ctx context.Context, p Proposal) error
	Get               func(id string) (Detail, error)
	List              func() []Summary
	RankCatalog       func(cards []Summary, sources map[string][]string, votes map[string]string)
	PrepareBuild      func(ctx context.Context, detail Detail, sections map[string]string, build *BuildSpec, input ExecuteInput) (Plan, error)
	ValidateProposals func(proposals []Proposal) error
}
