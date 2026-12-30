package contract

// Proposal contains a fully prepared local deliverable. The persistence layer
// assigns the card ID; content is immutable once the card is published.
type Proposal struct {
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

// ContextEvidence is a quotation from the exact private memory snapshot used
// by both preparation and review. It describes relevance, never permission.
type ContextEvidence struct {
	Version string `json:"version"`
	Quote   string `json:"quote"`
}
