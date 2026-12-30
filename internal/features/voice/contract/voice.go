// Package contract defines the product boundary of a realtime media session.
package contract

import (
	"context"
	"time"
)

type Session struct {
	Opening           *Opening `json:"-"`
	SessionID, CallID string
	InstallationID    string `json:"-"`
}
type Context struct {
	SpokenReply string `json:"-"`
	// RefreshSummary returns replacement base instructions once the call is active.
	// It is local to this call and never persisted or sent on the wire.
	RefreshSummary func(context.Context) string `json:"-"`
	// Changes closes when live guidance changes. Read the latest instructions
	// and subscribe again in one step, without replaying the call transcript.
	Changes             <-chan struct{}                  `json:"-"`
	CurrentInstructions func() (string, <-chan struct{}) `json:"-"`
	SummaryThroughSeq   int64                            `json:"summaryThroughSeq,omitempty"`
	Tools               []Tool                           `json:"tools,omitempty"`
	Instructions        string                           `json:"instructions"`
	Revision            string                           `json:"revision"`
	ThroughSeq          int64                            `json:"throughSeq"`
	CapturedAt          time.Time                        `json:"capturedAt"`
}

// Event contains only transcript/control metadata, never audio or credentials.
type Event struct {
	ID, Type, ItemID, ResponseID, UserItemID, Text string
	ContentIndex                                   int
}

type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}
type ToolCall struct {
	ID, Name, Arguments, UserItemID string
	Notify                          func(context.Context, PendingApproval) `json:"-"`
}

// PendingApproval exists only between the store, service and media worker.
// Only Question may be rendered into provider instructions.
type PendingApproval struct {
	ID, WorkID, CallID string
	Revision           int64
	Question           string
	Oral               bool
}
type VoiceAnswer struct {
	ItemID, ResponseID string
	Interrupted        bool
}
type TaskResult struct {
	Pending         *PendingApproval `json:"-"`
	SpokenReply     string           `json:"spokenReply,omitempty"`
	Truncated       bool             `json:"truncated,omitempty"`
	PublishedToChat bool             `json:"publishedToChat"`
	WorkID          string           `json:"workId"`
	Status          string           `json:"status"`
	Text            string           `json:"text,omitempty"`
	Error           string           `json:"error,omitempty"`
}
