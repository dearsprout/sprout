package contract

import (
	"encoding/json"
)

const (
	FollowupCurrent = "current"
	FollowupPrimary = "primary"
)

// Followup grants a scheduled assistant decision one query in one publication.
// The host, rather than a page script, resolves the chat destination.
type Followup struct {
	AppID   string
	Version string
	Call    Call
	Target  string
}

type FollowupEvidence struct {
	AppID    string          `json:"appId"`
	Version  string          `json:"version"`
	Query    string          `json:"query"`
	Revision int64           `json:"revision"`
	Data     json.RawMessage `json:"data"`
}
