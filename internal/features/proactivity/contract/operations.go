package contract

import (
	"context"
	"time"

	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
)

// Operations binds observation and publication rules to the transaction
// that reads the facts and commits the resulting decision.
type Operations struct {
	Gate                func(ScheduleFacts, time.Time) job.Decision
	Observe             func(ObservationFacts, time.Time) ObservationDecision
	AlreadyEvaluated    func(Packet, bool) bool
	ModelFailureReasons func() []string
	UnfinishedReasons   func() []string
	NextCheck           func(checked time.Time, value string) time.Time

	ObservationTrigger func(t Trigger, goals, progress, memory string, feedback map[string]string) *Trigger
	ContextSnapshot    func(value UserContext, err error) (*UserContext, string)
	PrepareContext     func(p *Packet)
	AppContent         func(state []byte) string
	AddApp             func(p *Packet, s App, remaining *int)
	ProjectHistory     func(ctx context.Context, p *Packet, checks HistoryChecks, rows []PriorRecord) error
	ProjectIdeaHistory func(ctx context.Context, p *Packet, checks HistoryChecks, rows []IdeaHistoryRecord) error
	IncludeIdeas       func(p *Packet, builtins []ideasdata.Summary)

	MaintenanceCandidates        func(ctx context.Context, p Packet, items []MaintenanceRow, retired []IdeaRetirement, checks MaintenanceChecks) ([]IdeaMaintenanceCandidate, error)
	CheckMaintenanceResults      func(b IdeaMaintenanceBatch, p Packet, current []IdeaMaintenanceCandidate) error
	CompareMaintenanceCandidates func(fixed, current []IdeaMaintenanceCandidate) error
	MergeExclusions              func(candidates []IdeaMaintenanceCandidate, excluded, recorded []IdeaMaintenanceExclusion) ([]IdeaMaintenanceExclusion, error)

	SettleSelection func(ctx context.Context, s *PreparedSelection) error
	NextEvaluation  func(p Packet) *Evaluation
	PlanDelivery    func(s PreparedSelection, o Opportunity, now func() time.Time) (DeliveryPlan, error)
	RejectionReason func(s Selection, key string) string
	DeliveryTime    func(o Opportunity, now time.Time) time.Time
}
