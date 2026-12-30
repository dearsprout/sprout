package contract

import (
	"time"
)

type Task struct {
	ID               string     `json:"id"`
	SessionID        string     `json:"sessionId"`
	Title            string     `json:"title"`
	Summary          string     `json:"summary"`
	Text             string     `json:"text"`
	Due              time.Time  `json:"due"`
	DeliveryDeadline *time.Time `json:"deliveryDeadline,omitempty"`
	Interval         int64      `json:"intervalSeconds,omitempty"`
	MaxRuns          int64      `json:"maxRuns,omitempty"`
	ScheduledRuns    int64      `json:"scheduledRuns,omitempty"`
	Cron             string     `json:"cron,omitempty"`
	TimeZone         string     `json:"timeZone,omitempty"`
	Mode             string     `json:"mode,omitempty"`
	PublicResearch   bool       `json:"publicResearch,omitempty"`
	State            string     `json:"state"`
	RunState         string     `json:"runState,omitempty"`
	SourceMessageID  string     `json:"sourceMessageId,omitempty"`
	CreatedByWorkID  string     `json:"-"`
	ArchivedAt       *time.Time `json:"archivedAt,omitempty"`
}

const (
	TaskReminder = "reminder"
	TaskFollowup = "followup"
)
