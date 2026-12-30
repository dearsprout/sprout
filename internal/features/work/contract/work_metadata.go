package contract

import "iter"

const (
	KindChat            = "chat"
	KindSubagent        = "subagent"
	KindResearch        = "research"
	KindMailbox         = "mailbox"
	KindAppTask         = "app_task"
	KindFeed            = "feed"
	KindFeedWire        = "feed_wire"
	KindFeedTopicPlan   = "feed_topic_plan"
	KindProactivity     = "proactivity"
	KindIdeas           = "ideas"
	KindGoalBookkeeping = "goal_bookkeeping"
	KindOnboardingTour  = "onboarding_tour"
)

// WorkMetadata describes a queue kind, independent of the model role selected
// for a particular request. A lower ClaimOrder wins at equal numeric priority.
type WorkMetadata struct {
	Kind                string
	Stored              string
	ClaimOrder          int
	Chat                bool
	Conversational      bool // chat and private delegates accept additional input
	BackgroundSilent    bool // status, activity and approval subject
	QuietEvents         bool // suppress lifecycle messages and session bumps
	Hidden              bool // excluded from session work lookups
	SingleLane          bool
	FeedControlled      bool
	FeedProduction      bool
	Observation         bool
	BlocksProactivity   bool // shared across sessions, also checked before delivery
	BlocksSessionReview bool // local to the session being considered
	Activity            bool
}

var kinds = [...]WorkMetadata{
	{Kind: KindChat, Chat: true, Conversational: true, Activity: true, BlocksSessionReview: true},
	{Kind: KindSubagent, Conversational: true, Activity: true},
	{Kind: KindResearch, Activity: true},
	{Kind: KindMailbox, QuietEvents: true},
	{Kind: KindAppTask},
	{Kind: KindFeed, ClaimOrder: 1, BackgroundSilent: true, SingleLane: true, FeedControlled: true, FeedProduction: true, BlocksProactivity: true},
	{Kind: KindFeedWire, Stored: "feed_continuation", ClaimOrder: -1, BackgroundSilent: true, QuietEvents: true, Hidden: true, SingleLane: true, FeedControlled: true, FeedProduction: true, BlocksProactivity: true},
	{Kind: KindFeedTopicPlan, ClaimOrder: 2, BackgroundSilent: true, QuietEvents: true, Hidden: true, SingleLane: true, FeedControlled: true, BlocksProactivity: true},
	{Kind: KindProactivity, ClaimOrder: 2, BackgroundSilent: true, QuietEvents: true, Hidden: true, SingleLane: true, Observation: true, BlocksProactivity: true},
	{Kind: KindIdeas, ClaimOrder: 2, BackgroundSilent: true, QuietEvents: true, Hidden: true, SingleLane: true, Observation: true, BlocksProactivity: true},
	{Kind: KindGoalBookkeeping, ClaimOrder: 3, BackgroundSilent: true, QuietEvents: true, Hidden: true, SingleLane: true, BlocksSessionReview: true},
	{Kind: KindOnboardingTour, BackgroundSilent: true, QuietEvents: true, Hidden: true, SingleLane: true},
}

// Kinds yields copies in a stable order for query construction.
func Kinds() iter.Seq[WorkMetadata] {
	return func(yield func(WorkMetadata) bool) {
		for _, m := range kinds {
			if m.Stored == "" {
				m.Stored = m.Kind
			}
			if !yield(m) {
				return
			}
		}
	}
}

var byKind = func() map[string]WorkMetadata {
	out := make(map[string]WorkMetadata, len(kinds)+1)
	for m := range Kinds() {
		out[m.Kind] = m
		out[m.Stored] = m
	}
	return out
}()

// Both the persisted name and the execution name identify the same kind.
func MetadataForWork(kind string) WorkMetadata { return byKind[kind] }

func (s Submission) KindPolicy() WorkMetadata { return MetadataForWork(s.Kind) }

func (w Work) Metadata() WorkMetadata {
	m := w.KindPolicy()
	m.BackgroundSilent = m.BackgroundSilent || w.BackgroundSilent
	return m
}

func (m WorkMetadata) BackgroundClaim(scheduled, publication, manual bool) bool {
	return scheduled || publication || !m.Conversational && !manual
}

func (m WorkMetadata) DelegationRecipient() bool { return m.Kind == KindSubagent || m.FeedProduction }
