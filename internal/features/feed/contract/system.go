package contract

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"strings"
	"time"
)

const ScheduleSystem = "system"

var ErrGenerationPaused = errors.New("feed generation is paused by the operator")

// SystemControls are service policy. They do not form part of a reader brief
// or a model prompt. System scheduling is on by default; Disabled is the
// operator's independent pause control.
type SystemControls struct {
	Disabled       bool `json:"disabled,omitempty"`
	EditionsPaused bool `json:"editionsPaused,omitempty"`
	ShortsPaused   bool `json:"shortsPaused,omitempty"`
	Holdout        bool `json:"holdout,omitempty"`
	ProviderBusy   bool `json:"providerBusy,omitempty"`
}

type SystemConfiguration struct {
	Policy   string          `json:"policy,omitempty"`
	Anchor   string          `json:"anchor,omitempty"`
	Controls *SystemControls `json:"controls,omitempty"`
}

// WithDefaults selects system-owned scheduling without replacing the stored
// anchor or operator controls when those fields are omitted.
func (c SystemConfiguration) WithDefaults() SystemConfiguration {
	if c.Policy == "" {
		c.Policy = ScheduleSystem
	}
	return c
}

func (c SystemConfiguration) Validate() error {
	if c.Policy != "" && c.Policy != ScheduleSystem && c.Policy != ScheduleActivity {
		return recorderr.ErrInvalid
	}
	if c.Anchor != "" {
		clock, err := time.Parse("15:04", c.Anchor)
		if err != nil || clock.Format("15:04") != c.Anchor {
			return recorderr.ErrInvalid
		}
	}
	return nil
}

func (s Schedule) systemMinute(local time.Time) int {
	digest := sha256.Sum256([]byte(strings.Join([]string{"sprout.feed/wake/v1", s.TimeZone, s.Time, s.PhaseSeed, local.Format("2006-01-02T15")}, "\x00")))
	return int(binary.BigEndian.Uint32(digest[:4]) % 60)
}

// EarlyCandidate is the same civil slot as its scheduled candidate. Before
// its phase it can only be granted by the empty-Feed release policy.
func (s Schedule) EarlyCandidate(now time.Time) (*ScheduleCandidate, error) {
	if !s.Enabled || s.Policy != ScheduleSystem {
		return nil, nil
	}
	zone, err := scheduleLocation(s.TimeZone)
	if err != nil {
		return nil, err
	}
	local := now.In(zone)
	if local.Minute() >= s.systemMinute(local) {
		return nil, nil
	}
	at := now.UTC().Truncate(time.Minute)
	candidate, err := s.findCandidate(at, at.Add(time.Hour), time.Minute, time.Time{})
	if err != nil || candidate == nil || candidate.LocalDay != local.Format(time.DateOnly) || candidate.Hour != local.Hour() {
		return nil, err
	}
	candidate.Early = true
	return candidate, nil
}
