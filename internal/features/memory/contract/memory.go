package contract

import (
	"errors"
	"time"
)

// MemoryProgress contains scheduling metadata only. Conversation content stays in the
// visible transcript and is re-read before applying an observation.
type MemoryProgress struct {
	Reviewed map[string]int64 `json:"reviewed"`
	Day      string           `json:"day"` // First local date not yet reconciled.
	Through  int64            `json:"through,omitempty"`
	// Event numbers and local dates only, discarded after nightly processing.
	DeleteOnly    map[int64]string       `json:"deleteOnly,omitempty"`
	NightlyRetry  MemoryRetry            `json:"nightlyRetry,omitzero"`
	ReviewRetries map[string]MemoryRetry `json:"reviewRetries,omitempty"`
}

type MemoryRetry struct {
	Head     int64     `json:"head,omitempty"` // Review only.
	Day      string    `json:"day"`            // Local failure date, independent of the unread date.
	Failures int       `json:"failures"`
	Next     time.Time `json:"next"`
}

type MemoryHead struct {
	Session string
	Seq     int64
	At      time.Time
	Primary bool
	Busy    bool
}

type MemoryMessage struct {
	Seq        int64     `json:"seq"`
	At         time.Time `json:"at"`
	Session    string    `json:"session"`
	Role       string    `json:"role"`
	Text       string    `json:"text"`
	DeleteOnly bool      `json:"deleteOnly,omitempty"`
}

type MemoryWindow struct {
	Session     string
	Latest      bool
	After       int64
	From, Until time.Time
}

const (
	Review  = "review"
	Nightly = "nightly"
)

var ErrMemoryProposal = errors.New("invalid memory proposal")

type MemoryResult struct {
	Facts, Changes, Rejected int
	DeleteOnly               []int64
}

type MemoryHit struct {
	ID   string `json:"id"`
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
}
