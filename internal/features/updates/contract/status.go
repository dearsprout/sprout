// Package contract defines the lifecycle shared by the local and HTTP clients.
package contract

import (
	"context"
	"time"
)

type UpdateProblem struct {
	Code    string `json:"code"`
	Message string `json:"error"`
}

func (p *UpdateProblem) Error() string { return p.Message }

type UpdateResult struct {
	ID          string         `json:"id"`
	FromVersion string         `json:"fromVersion"`
	ToVersion   string         `json:"toVersion"`
	Success     bool           `json:"success"`
	FinishedAt  time.Time      `json:"finishedAt"`
	Error       *UpdateProblem `json:"error,omitempty"`
}
type UpdateStatus struct {
	CurrentVersion  string         `json:"currentVersion"`
	LatestVersion   string         `json:"latestVersion,omitempty"`
	Mode            string         `json:"mode"`
	State           string         `json:"state"`
	Progress        int            `json:"progress"`
	LastCheckedAt   *time.Time     `json:"lastCheckedAt,omitempty"`
	ReleaseNotesURL string         `json:"releaseNotesUrl,omitempty"`
	Error           *UpdateProblem `json:"error,omitempty"`
	Managed         bool           `json:"managed"`
	OperationID     string         `json:"operationId,omitempty"`
	LastResult      *UpdateResult  `json:"lastResult,omitempty"`
}

type Service interface {
	Status() UpdateStatus
	Check(context.Context) (UpdateStatus, error)
	Apply(context.Context) (UpdateStatus, error)
	SetMode(context.Context, string) (UpdateStatus, error)
}
