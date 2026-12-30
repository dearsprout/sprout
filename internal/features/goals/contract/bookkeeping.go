package contract

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

const (
	BookkeepingKind = workdata.KindGoalBookkeeping
	IdlePeriod      = 2 * time.Minute
	PulsePeriod     = 6 * time.Hour
	WindowSize      = 48
	PulseSize       = 12
	NoAttention     = "does_not_need_attention"
	ActionRequired  = "user_action_required"
	NewInformation  = "new_information"
)

func TrackingID(key string) string { return fmt.Sprintf("tracking-%x", sha256.Sum256([]byte(key))) }
func ValidTrackingKey(key string) bool {
	return len(key) > 0 && len(key) <= 128 && !strings.ContainsFunc(key, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_')
	})
}

type BookkeepingStore interface {
	LoadBookkeeping(context.Context, workdata.Work, time.Time) (Ledger, error)
	CommitBookkeeping(context.Context, workdata.Work, Ledger, []Posting) error
}

type Statement struct {
	Seq  int64     `json:"-"`
	ID   string    `json:"messageId"`
	Role string    `json:"role"`
	Text string    `json:"text"`
	At   time.Time `json:"at"`
}

type Citation struct {
	MessageID string `json:"messageId"`
	Quote     string `json:"quote"`
}

type Ledger struct {
	SessionID     string
	Epoch, Cursor int64
	ObservedAt    time.Time
	Messages      []Statement
	Inventory     []Record
	Claims        []Citation
}

func (l Ledger) Through() int64 {
	if len(l.Messages) == 0 {
		return l.Cursor
	}
	return l.Messages[len(l.Messages)-1].Seq
}

type Record struct {
	Goal
	ReviewedAt *time.Time `json:"-"`
	Recent     []Entry    `json:"recent,omitempty"`
}

type Activity struct {
	Body     string     `json:"body"`
	Evidence []Citation `json:"evidence"`
}

// Posting is host-built. The model never chooses a session, revision, or
// writable source. A private review can only change display fields.
type Posting struct {
	Before     Record
	After      Goal
	Activities []Activity
	Reviewed   bool
}

type CurrentTracking struct {
	ID          string     `json:"id"`
	Title       string     `json:"title"`
	Summary     string     `json:"current_state"`
	Status      string     `json:"status"`
	Revision    int64      `json:"revision"`
	TrackingKey string     `json:"trackingKey,omitempty"`
	FollowUpAt  *time.Time `json:"follow_up_at"`
}
