package feed

import (
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	"slices"
)

type WireFrame struct {
	UnitKey string         `json:"unitKey,omitempty"`
	Unit    *feeddata.Post `json:"unit,omitempty"`
	Done    bool           `json:"done,omitempty"`
	Units   *int           `json:"units,omitempty"`
	Busy    bool           `json:"busy,omitempty"`
	Reason  string         `json:"reason,omitempty"`
}

// Wire exposes durable worker availability and model candidates to transport.
// Queue, receipts, cancellation and replay belong to persistent Wire jobs.
type Wire struct{ candidates func() []string }

func NewWire(candidates []string) *Wire {
	ids := slices.Clone(candidates)
	return NewLiveWire(func() []string { return ids })
}

func NewLiveWire(load func() []string) *Wire { return &Wire{candidates: load} }

func (w *Wire) Candidates() []string {
	if w == nil || w.candidates == nil {
		return nil
	}
	return slices.Clone(w.candidates())
}

func (w *Wire) Available() bool { return len(w.Candidates()) != 0 }
