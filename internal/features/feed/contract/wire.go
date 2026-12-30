package contract

import (
	"net/url"
	"strings"
	"time"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

const MaxWireUnits = 4

type WireRequest struct {
	ID     string
	Locale string
}

type WirePlan struct {
	UseCachedTopics bool `json:"useCachedTopics,omitempty"`
	Feed            Plan
	Model           string
	PriorBodies     map[string][]string `json:"-"`
}

// WireDraft binds a streamed draft to the normalized card content.
type WireDraft struct {
	Draft      Draft
	SourceKey  string
	BodyDigest string
}

func WireSourceKey(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return ""
	}
	parsed.Host = strings.ToLower(parsed.Host)
	parsed.RawQuery, parsed.Fragment, parsed.ForceQuery = "", "", false
	return parsed.String()
}

// WireWorkKind is internal work. HTTP clients refer to the batch ID instead.
const WireWorkKind = workdata.KindFeedWire

const (
	WireQueueBudget = 3 * time.Minute
	WireRunBudget   = 5 * time.Minute
)

type WireBatch struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	Units  int    `json:"units"`
}

type WireReceipt struct {
	Seq  int  `json:"seq"`
	Post Post `json:"unit"`
}

type WireProgress struct {
	WireBatch
	Receipts []WireReceipt `json:"receipts"`
}

type WireJob struct {
	Plan     WirePlan
	Deadline time.Time
	Units    int
	Reason   string
}

func ValidWireReason(reason string) bool {
	switch reason {
	case "complete", "quiet", "interrupted", "failed", "source_unavailable":
		return true
	}
	return false
}
