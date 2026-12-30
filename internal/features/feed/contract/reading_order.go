package contract

import (
	"time"
)

const (
	WireRetention               = 12 * time.Hour
	MaxWireBatches              = 64
	EditionNotificationLifetime = 30 * time.Minute
)

func (schedule Schedule) NextAvailable(now time.Time, available func(ScheduleCandidate, time.Time) (string, error)) (*time.Time, error) {
	candidate, err := schedule.DueCandidate(now)
	if err != nil {
		return nil, err
	}
	if candidate != nil && (schedule.Revision == 0 || !candidate.OpensAt.Before(schedule.UpdatedAt.Truncate(time.Minute))) {
		reason, err := available(*candidate, now)
		if err != nil {
			return nil, err
		}
		if reason == "" {
			at := maxTime(candidate.OpensAt, now.Truncate(time.Minute))
			return &at, nil
		}
	}
	for from := now.Truncate(time.Minute).Add(time.Minute); from.Before(now.Add(72 * time.Hour)); {
		candidate, err := schedule.NextCandidate(from)
		if err != nil || candidate == nil {
			return nil, err
		}
		reason, err := available(*candidate, candidate.OpensAt)
		if err != nil {
			return nil, err
		}
		if reason == "" {
			return &candidate.OpensAt, nil
		}
		from = candidate.OpensAt.Add(time.Minute)
	}
	return nil, nil
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
