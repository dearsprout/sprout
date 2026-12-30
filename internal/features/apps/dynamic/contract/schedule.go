package contract

import (
	"encoding/json"
	"time"
)

const (
	ScheduleActive    = "active"
	SchedulePaused    = "paused"
	ScheduleCompleted = "completed"
	ScheduleDeleted   = "deleted"
	ScheduleStale     = "stale"
)

func ValidScheduleID(id string) bool { return idPattern.MatchString(id) }

// ScheduleInput binds a named action to one published version and one timing rule.
type ScheduleInput struct {
	ID       string          `json:"id,omitempty"`
	Version  string          `json:"version"`
	Action   string          `json:"action"`
	Args     json.RawMessage `json:"args,omitempty"`
	RunAt    *time.Time      `json:"runAt,omitempty"`
	Cron     string          `json:"cron,omitempty"`
	TimeZone string          `json:"timeZone,omitempty"`
	MaxRuns  *int64          `json:"maxRuns,omitempty"`
}

type Schedule struct {
	ScheduleInput
	AppID         string     `json:"appId"`
	Status        string     `json:"status"`
	NextRunAt     *time.Time `json:"nextRunAt,omitempty"`
	ScheduledRuns int64      `json:"scheduledRuns"`
}

func (s Schedule) LimitReached() bool { return s.MaxRuns != nil && s.ScheduledRuns >= *s.MaxRuns }

type ScheduleRun struct {
	ScheduledFor time.Time  `json:"scheduledAt"`
	StartedAt    time.Time  `json:"startedAt"`
	FinishedAt   *time.Time `json:"finishedAt,omitempty"`
	Status       string     `json:"status"`
	Attempts     int        `json:"attempts"`
	Revision     *int64     `json:"revision,omitempty"`
	Error        string     `json:"error,omitempty"`
}
