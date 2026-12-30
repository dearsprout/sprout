package contract

import (
	"time"
)

const TaskRunPageSize = 50

type TaskRun struct {
	ID              string     `json:"id"`
	State           string     `json:"state"`
	Trigger         string     `json:"trigger"`
	ScheduledFor    time.Time  `json:"scheduledAt"`
	StartedAt       *time.Time `json:"startedAt,omitempty"`
	FinishedAt      *time.Time `json:"finishedAt,omitempty"`
	WorkID          string     `json:"workId,omitempty"`
	DeliveryState   string     `json:"deliveryState,omitempty"`
	SkipReason      string     `json:"skipReason,omitempty"`
	ExecutionReason string     `json:"executionReason,omitempty"`
	DeliveryReason  string     `json:"deliveryReason,omitempty"`
}
