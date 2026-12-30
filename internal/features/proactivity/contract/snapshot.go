package contract

import (
	"context"
	"time"
	"unicode/utf8"

	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func LocalMessageSource(sid string, m Message) LocalSource {
	s := LocalSource{ID: "message:" + m.ID, Kind: "messages", SessionID: sid}
	s.Digest = Digest(struct {
		Session string
		Message Message
	}{sid, m})
	m.Text = BoundContext(m.Text, 8192)
	s.Message = &m
	return s
}

// Goal facts are the durable provenance of a published idea. Keep the
// projection independent of API display fields and private review schedules.
type ideaGoalFacts struct {
	ID           string                `json:"id"`
	ParentGoalID string                `json:"parentGoalId,omitempty"`
	Source       goalsdata.Source      `json:"source"`
	TrackingKey  string                `json:"trackingKey,omitempty"`
	Body         string                `json:"body"`
	Title        string                `json:"title,omitempty"`
	Summary      string                `json:"summary,omitempty"`
	Category     workdata.GoalCategory `json:"category,omitempty"`
	Status       string                `json:"status"`
	Revision     int64                 `json:"revision"`
	CreatedAt    *time.Time            `json:"createdAt,omitempty"`
	UpdatedAt    *time.Time            `json:"updatedAt,omitempty"`
	LastEventAt  *time.Time            `json:"lastEventAt,omitempty"`
}

func LocalGoalSource(sid string, g goalsdata.Goal) LocalSource {
	s := LocalSource{ID: "goal:" + g.ID, Kind: "goals", SessionID: sid}
	s.Digest = Digest(struct {
		Session string
		Goal    ideaGoalFacts
	}{sid, ideaGoalFacts{g.ID, g.ParentGoalID, g.Source, g.TrackingKey, g.Body, g.Title, g.Summary, g.Category, g.Status, g.Revision, g.CreatedAt, g.UpdatedAt, g.LastEventAt}})
	g.SourceSessionID, g.AttentionKind, g.NextDueAt, g.FollowUpAt = "", "", nil, nil
	g.Body = BoundContext(g.Body, 8192)
	s.Goal = &g
	return s
}

func LocalProgressSource(sid string, g GoalProgress) LocalSource {
	s := LocalSource{ID: "progress:" + g.GoalID + ":" + g.ID, Kind: "progress", SessionID: sid}
	s.Digest = Digest(struct {
		Session  string
		Progress GoalProgress
	}{sid, g})
	g.Body = BoundContext(g.Body, 8192)
	s.Progress = &g
	return s
}

func ProactiveFactSignature(p Packet, connectorFacts []string) string {
	return Digest(struct {
		Messages        []Message
		Goals           []goalsdata.Goal
		Progress        []GoalProgress
		Context         *UserContext
		Capabilities    []ideasdata.Capability
		Definitions     []connectorcontract.ResearchDefinition
		ResearchVersion int
		ConnectorFacts  []string
		ResearchEpoch   int64
		IdeaFeedback    map[string]string `json:",omitempty"`
		Apps            []App             `json:",omitempty"`
		Guidance        string            `json:",omitempty"`
	}{p.Messages, p.Goals, p.Progress, p.UserContext, p.Capabilities, p.ConnectorDefinitions, ResearchVersion, connectorFacts, p.ResearchEpoch, p.IdeaFeedback, p.Apps, p.FollowupGuidance})
}

func ProactiveSourceIDs(p Packet) []string {
	var ids []string
	for _, source := range p.ConnectorSources {
		ids = append(ids, source.ID)
	}
	return ids
}

func BoundContext(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

type HistoryChecks interface {
	Local(context.Context, *LocalResearch) error
	Skills(context.Context, *CapabilityResearch) error
	Changed(context.Context, *LocalResearch) (bool, error)
	Connectors(context.Context, []ConnectorSource) (bool, error)
}

type PriorRecord struct {
	Item       Prior
	Connectors []ConnectorSource
	Capability *CapabilityResearch
	Local      *LocalResearch
	Visible    bool
}

type IdeaHistoryRecord struct {
	Item       IdeaHistory
	Connectors []ConnectorSource
	Public     []PublicSource
	Capability *CapabilityResearch
	Local      *LocalResearch
}
