package contract

import (
	"encoding/json"
)

// Desk is the publication ledger. Each editorial seat owns a separate Run.
type Desk struct {
	Plan        json.RawMessage `json:"plan"`
	Generation  json.RawMessage `json:"feed,omitempty"`
	Publication string          `json:"publication,omitempty"`
}
