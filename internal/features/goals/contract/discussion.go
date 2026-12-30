package contract

import (
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
)

// DiscussionContext contains the accepted reference and current source data.
type DiscussionContext struct {
	Reference       chatdata.Card `json:"reference"`
	SourceAvailable bool          `json:"sourceAvailable"`
	Body            string        `json:"body,omitempty"`
	Status          string        `json:"status,omitempty"`
	Source          Source        `json:"source,omitempty"`
	Revision        int64         `json:"revision,omitempty"`
}
