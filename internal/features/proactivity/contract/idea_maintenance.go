package contract

import (
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	"time"
)

const IdeaMaintenanceLimit = 100

// Candidate is private checkpoint evidence. ModelInput deliberately omits the
// database binding; a model cannot nominate another effective source set.
type IdeaMaintenanceCandidate struct {
	IdeaID              string               `json:"ideaId"`
	Key                 string               `json:"key"`
	ContractDigest      string               `json:"contractDigest"`
	OriginalLocalDigest string               `json:"originalLocalDigest"`
	PublicSourcesDigest string               `json:"publicSourcesDigest,omitempty"`
	PreviousRevision    int64                `json:"previousRevision"`
	AuthoredAt          time.Time            `json:"authoredAt"`
	Detail              ideasdata.Detail     `json:"detail"`
	Sections            map[string]string    `json:"sections"`
	Build               *ideasdata.BuildSpec `json:"build,omitempty"`
	EffectiveLocal      *LocalResearch       `json:"effectiveLocal"`
	ChangedGoals        []goalsdata.Goal     `json:"changedGoals"`
}

type IdeaMaintenanceItem struct {
	ID     string `json:"id"`
	State  string `json:"state"`
	Reason string `json:"reason"`
}

// Retention is a fresh judgment about the original immutable contract. It is
// neither an edited card nor consent to execute any of its items.
type IdeaMaintenanceDecision struct {
	IdeaID          string                `json:"ideaId"`
	ContractDigest  string                `json:"contractDigest"`
	Retain          bool                  `json:"retain"`
	Items           []IdeaMaintenanceItem `json:"items"`
	Evidence        []Citation            `json:"evidence"`
	EvidenceGoalIDs []string              `json:"evidenceGoalIds,omitempty"`
	Reason          string                `json:"reason"`
}

type IdeaMaintenanceReview struct {
	IdeaID  string `json:"ideaId"`
	Approve bool   `json:"approve"`
	Reason  string `json:"reason"`
}

type IdeaMaintenanceResult struct {
	Decision IdeaMaintenanceDecision `json:"decision"`
	Review   IdeaMaintenanceReview   `json:"review"`
}

func (c IdeaMaintenanceCandidate) ContractValid() bool {
	return c.IdeaID != "" && c.Detail.ID == c.IdeaID && c.Key != "" && c.ContractDigest == Digest(struct {
		Detail   ideasdata.Detail
		Sections map[string]string
		Build    *ideasdata.BuildSpec
	}{c.Detail, c.Sections, c.Build})
}

func (c IdeaMaintenanceCandidate) ValidateDecision(p Packet, d IdeaMaintenanceDecision) bool {
	if !c.ContractValid() || d.IdeaID != c.IdeaID || d.ContractDigest != c.ContractDigest || !Text(d.Reason, 1600) || len(d.Items) != len(c.Detail.Items) || len(d.Evidence) > 0 && !p.CitationsValid(d.Evidence) {
		return false
	}
	seen := map[string]bool{}
	remaining := false
	for _, item := range d.Items {
		if seen[item.ID] || !Text(item.Reason, 1200) {
			return false
		}
		seen[item.ID] = true
		found := false
		for _, original := range c.Detail.Items {
			found = found || original.ID == item.ID
		}
		if !found {
			return false
		}
		switch item.State {
		case "remaining":
			remaining = true
		case "unknown":
			remaining = true
		case "completed":
		default:
			return false
		}
	}
	newer := false
	for _, citation := range d.Evidence {
		for _, message := range p.WithLocalEvidence().Messages {
			newer = newer || message.ID == citation.MessageID && message.Role == "user" && message.At.After(c.AuthoredAt)
		}
	}
	userEvidence := newer
	goalSeen := map[string]bool{}
	for _, id := range d.EvidenceGoalIDs {
		if goalSeen[id] {
			return false
		}
		goalSeen[id] = true
		found := false
		for _, g := range c.ChangedGoals {
			found = found || id == g.ID
		}
		if !found {
			return false
		}
		newer = true
	}
	return newer && (d.Retain && remaining || !d.Retain && userEvidence)
}

// Batch is private final-apply evidence, omitted from model packet projections.
type IdeaMaintenanceBatch struct {
	Version     int                        `json:"version,omitempty"`
	Exclusions  []IdeaMaintenanceExclusion `json:"exclusions,omitempty"`
	Candidates  []IdeaMaintenanceCandidate `json:"candidates"`
	Results     []IdeaMaintenanceResult    `json:"results"`
	Retirements []IdeaRetirement           `json:"retirements"`
}

// Exclusion is a monotonic, work-local host observation, never an authorization
// proof. A later successful read cannot re-admit a card in the same work.
type IdeaMaintenanceExclusion struct {
	IdeaID          string    `json:"ideaId"`
	CandidateDigest string    `json:"candidateDigest"`
	SourcesDigest   string    `json:"sourcesDigest"`
	Reason          string    `json:"reason"`
	Stage           string    `json:"stage"`
	ObservedAt      time.Time `json:"observedAt"`
}

type IdeaMaintenanceAdmission struct {
	Candidates []IdeaMaintenanceCandidate `json:"candidates"`
	Exclusions []IdeaMaintenanceExclusion `json:"exclusions"`
}

func MaintenanceExcluded(exclusions []IdeaMaintenanceExclusion, id string) bool {
	for _, e := range exclusions {
		if e.IdeaID == id {
			return true
		}
	}
	return false
}

func MaintenanceExclusionsValid(candidates []IdeaMaintenanceCandidate, exclusions []IdeaMaintenanceExclusion) bool {
	seen := map[string]bool{}
	for _, e := range exclusions {
		if seen[e.IdeaID] || e.ObservedAt.IsZero() {
			return false
		}
		seen[e.IdeaID] = true
		switch e.Reason {
		case "public_unavailable", "public_timeout", "public_changed", "public_expired", "public_unverified":
		default:
			return false
		}
		switch e.Stage {
		case "load", "decision", "review", "restore", "complete", "commit":
		default:
			return false
		}
		found := false
		for _, c := range candidates {
			if c.IdeaID == e.IdeaID {
				found = e.CandidateDigest == Digest(c) && e.SourcesDigest == c.PublicSourcesDigest && c.PublicSourcesDigest != ""
			}
		}
		if !found {
			return false
		}
	}
	return true
}
