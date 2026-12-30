package contract

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// DeliveryPacket is the private, leased snapshot for one selected outcome.
// The original draft is an upper bound on content, never permission to act.
type DeliveryPacket struct {
	EvidenceApps       []AppCitation       `json:"evidenceApps,omitempty"`
	LocalResearch      *LocalResearch      `json:"localResearch,omitempty"`
	Key                string              `json:"key"`
	Token              string              `json:"token"`
	SessionID          string              `json:"sessionId"`
	WorkID             string              `json:"workId"`
	Model              string              `json:"model"`
	Draft              string              `json:"draft"`
	OutboxPayload      json.RawMessage     `json:"outboxPayload"`
	OutboxJobID        string              `json:"outboxJobId"`
	ExpiresAt          time.Time           `json:"expiresAt"`
	OriginalEpoch      int64               `json:"originalEpoch"`
	Context            Packet              `json:"context"`
	PublicSources      []PublicSource      `json:"publicSources,omitempty"`
	ConnectorSources   []ConnectorSource   `json:"connectorSources,omitempty"`
	CapabilityResearch *CapabilityResearch `json:"capabilityResearch,omitempty"`
}

type DeliveryDecision struct {
	Reason string `json:"reason,omitempty"`
	Send   bool   `json:"send"`
	Text   string `json:"text"`
}

func (d DeliveryDecision) Validate() error {
	if !d.Send {
		if d.Text != "" {
			return fmt.Errorf("%w: suppressed delivery must be empty", recorderr.ErrInvalid)
		}
		return nil
	}
	if !Text(d.Text, 6000) || strings.TrimSpace(d.Text) == "" {
		return fmt.Errorf("%w: invalid delivery text", recorderr.ErrInvalid)
	}
	return nil
}
