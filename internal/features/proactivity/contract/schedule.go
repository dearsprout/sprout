package contract

import (
	"encoding/json"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/job"
)

type ScheduleFacts struct {
	Busy                   bool
	LastCheck, LastFailure time.Time
	Failures               int
}

type ObservationFacts struct {
	Current, Previous Packet
	LastCheck         time.Time
	NextCheckAt       string
	Retry             bool
	Verified          map[string]time.Time
}

type ObservationDecision struct {
	job.Decision
	CanCatchUp bool
	Changed    bool
	Due        bool
}

// An invalid optional appointment must not discard a valid review.
func (s *Selection) UnmarshalJSON(raw []byte) error {
	type fields Selection
	var input struct {
		*fields
		NextCheckAt json.RawMessage `json:"nextCheckAt"`
	}
	input.fields = (*fields)(s)
	if err := json.Unmarshal(raw, &input); err != nil {
		return err
	}
	s.NextCheckAt = ""
	_ = json.Unmarshal(input.NextCheckAt, &s.NextCheckAt)
	return nil
}
