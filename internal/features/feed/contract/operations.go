package contract

import (
	context "context"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	time "time"
)

// Operations defines the domain callbacks needed by persistence.
type Operations struct {
	Schedule            SchedulePolicy
	ResolveIcon         func(topic string, draft Draft) string
	AppendMemory        func(private *proactivitydata.UserContext, packet *ReaderContext) error
	CurrentDraftContext func(ctx context.Context, reader PublicationReader, workID string, plan Plan, drafts []Draft, editorial FinalEditorialContext) ([]Draft, []string, error)
	NewEdition          func(at time.Time, zone string) (Edition, error)
	ParseDraft          func(text string) (Draft, error)
	ParsePublication    func(text string) (Publication, error)
}
