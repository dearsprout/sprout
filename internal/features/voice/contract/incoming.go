package contract

import (
	"context"
	"time"
)

const (
	Ringing      = "ringing"
	Answered     = "answered"
	Declined     = "declined"
	Missed       = "missed"
	Cancelled    = "cancelled"
	Unreachable  = "failed"
	RingDuration = 45 * time.Second
)

// Opening is host-supplied call context. It never enters a user turn.
type Opening struct {
	Reason  string `json:"reason"`
	Content string `json:"content"`
}

type Incoming struct {
	ID        string    `json:"id"`
	SessionID string    `json:"sessionId"`
	Reason    string    `json:"reason"`
	Status    string    `json:"status"`
	ExpiresAt time.Time `json:"expiresAt"`
	CallID    string    `json:"callId,omitempty"`
	Content   string    `json:"-"`
}

type IncomingAPI interface {
	Listen() func()
	Lookup(context.Context, string) (Incoming, error)
	Answer(context.Context, string, string) (StartResult, error)
	Decline(context.Context, string) (Incoming, error)
	Dial(context.Context, string, StartRequest) (StartResult, bool, error)
}
