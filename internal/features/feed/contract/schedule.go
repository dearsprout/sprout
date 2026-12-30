package contract

import (
	"fmt"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"strings"
	"time"
	_ "time/tzdata"
)

const (
	TriggerManual    = "manual"
	TriggerScheduled = "scheduled"
	ScheduledBrief   = "Pick a concrete subject that fits the supplied Feed preference. Write in the language requested in the preference, or in the language of the preference itself. If no source was supplied, do not present unverified developments as news."
	LaneEdition      = "edition"
	LanePulse        = "pulse"
	LaneWire         = "wire"
	ScheduleActivity = "activity"
	AdmissionWindow  = 12 * time.Minute
	MaxDailyPulses   = 3
)

type Schedule struct {
	NotifyEdition    bool      `json:"notifyEdition"`
	NotifyEditionSet bool      `json:"-"`
	PhaseSeed        string    `json:"-"`
	Policy           string    `json:"policy,omitempty"`
	Enabled          bool      `json:"enabled"`
	Time             string    `json:"time"`
	TimeZone         string    `json:"timeZone"`
	Revision         int64     `json:"revision"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

func (s Schedule) Validate() error {
	if s.Policy != "" && s.Policy != ScheduleActivity && s.Policy != ScheduleSystem {
		return fmt.Errorf("%w: invalid feed schedule policy", recorderr.ErrInvalid)
	}
	clock, err := time.Parse("15:04", s.Time)
	if err != nil || clock.Format("15:04") != s.Time {
		return fmt.Errorf("%w: time must be HH:MM", recorderr.ErrInvalid)
	}
	_, err = scheduleLocation(s.TimeZone)
	return err
}

func ScheduledLane(slot string) string {
	if slot == "" {
		return ""
	}
	if strings.HasPrefix(slot, "wire:") {
		return LaneWire
	}
	if strings.HasPrefix(slot, "pulse:") {
		return LanePulse
	}
	return LaneEdition
}

func scheduleLocation(zone string) (*time.Location, error) {
	if zone != "" && zone != "Local" && len(zone) <= 128 {
		location, err := time.LoadLocation(zone)
		if err == nil {
			return location, nil
		}
	}
	return nil, fmt.Errorf("%w: timeZone must be an IANA time zone", recorderr.ErrInvalid)
}

// ScheduleCandidate identifies a real local-hour window. The policy may still
// decide to leave the hour quiet.
type ScheduleCandidate struct {
	Slot     string
	Lane     string
	LocalDay string
	Hour     int
	After    int
	OpensAt  time.Time
	ClosesAt time.Time
	Early    bool
	System   bool
}

func (s Schedule) DueCandidate(now time.Time) (*ScheduleCandidate, error) {
	start := now.UTC().Truncate(time.Minute)
	window := AdmissionWindow
	if s.Policy == ScheduleSystem {
		window = time.Hour
	}
	return s.findCandidate(start, start.Add(-window), -time.Minute, now)
}

func (s Schedule) NextCandidate(from time.Time) (*ScheduleCandidate, error) {
	start := from.UTC().Truncate(time.Minute)
	return s.findCandidate(start, start.Add(72*time.Hour), time.Minute, time.Time{})
}

func (s Schedule) findCandidate(start, end time.Time, step time.Duration, due time.Time) (*ScheduleCandidate, error) {
	if !s.Enabled {
		return nil, nil
	}
	if s.Policy != ScheduleActivity && s.Policy != ScheduleSystem {
		return nil, recorderr.ErrInvalid
	}
	location, err := scheduleLocation(s.TimeZone)
	if err != nil {
		return nil, err
	}
	clock, err := time.Parse("15:04", s.Time)
	if err != nil {
		return nil, err
	}
	for at := start; at != end; at = at.Add(step) {
		local := at.In(location)
		minute, closes := clock.Minute(), at.Add(AdmissionWindow)
		if s.Policy == ScheduleSystem {
			minute = s.systemMinute(local)
			closes = at.Add(time.Duration(60-local.Minute()) * time.Minute)
		}
		if local.Minute() != minute || !due.IsZero() && !due.Before(closes) {
			continue
		}
		slot, lane := "", ""
		switch {
		case local.Hour() == clock.Hour():
			slot, lane = local.Format("2006-01-02T15:04")+"@"+s.TimeZone, LaneEdition
		case s.Policy == ScheduleActivity || s.Policy == ScheduleSystem:
			slot, lane = "pulse:"+local.Format(time.DateOnly)+"@"+s.TimeZone+"#"+local.Format("15"), LanePulse
		}
		if slot != "" {
			return &ScheduleCandidate{
				Slot: slot, Lane: lane, LocalDay: local.Format(time.DateOnly),
				Hour: local.Hour(), After: (local.Hour() - clock.Hour() + 24) % 24,
				OpensAt: at, ClosesAt: closes, System: s.Policy == ScheduleSystem,
			}, nil
		}
	}
	return nil, nil
}
