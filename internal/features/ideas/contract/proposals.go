package contract

// Proposal contains a fully prepared local deliverable. The persistence layer
// assigns the card ID; content is immutable once the card is published.
type Proposal struct {
	SceneDate            string            `json:"sceneDate,omitempty"`
	Review               *Assessment       `json:"review,omitempty"`
	Key                  string            `json:"key"`
	Detail               Detail            `json:"detail"`
	Sections             map[string]string `json:"sections"`
	Build                *BuildSpec        `json:"build,omitempty"`
	EvidenceMessageIDs   []string          `json:"evidenceMessageIds"`
	EvidenceContext      *ContextEvidence  `json:"evidenceContext,omitempty"`
	EvidenceSourceIDs    []string          `json:"evidenceSourceIds,omitempty"`
	EvidenceConnectorIDs []string          `json:"evidenceConnectorIds,omitempty"`
}

// ContextEvidence records relevance, never permission. Only the host may set
// SceneDate, in which case Quote is local time instead of a memory excerpt.
type ContextEvidence struct {
	SceneDate string `json:"sceneDate,omitempty"`
	Version   string `json:"version"`
	Quote     string `json:"quote"`
}
