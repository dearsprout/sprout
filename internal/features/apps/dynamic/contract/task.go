package contract

import (
	"errors"
	"strings"
	"unicode/utf8"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

const TaskWorkKind = workdata.KindAppTask

var ErrTaskForbidden = errors.New("app_task_forbidden")

var ErrTaskExpired = errors.New("app_task_expired")

type TaskRequest struct {
	ID            string `json:"-"`
	Message       string `json:"message"`
	ExpectsAction string `json:"expectsAction"`
}

type TaskHandle struct {
	TaskID    string `json:"taskId"`
	AgentID   string `json:"agentId"`
	MessageID string `json:"messageId"`
}

type TaskStatus struct {
	TaskHandle
	Status               string `json:"status"`
	ReturnContractStatus string `json:"returnContractStatus"`
	ExpectedAction       string `json:"expectedAction"`
	CompletedAction      string `json:"completedAction,omitempty"`
	Revision             *int64 `json:"revision,omitempty"`
	FailureReason        string `json:"failureReason,omitempty"`
}

func (t TaskRequest) Normalize() (TaskRequest, error) {
	t.Message = strings.TrimSpace(t.Message)
	if t.Message == "" || len(t.Message) > 8<<10 || !utf8.ValidString(t.Message) ||
		strings.ContainsRune(t.Message, 0) || !NamePattern.MatchString(t.ExpectsAction) {
		return TaskRequest{}, recorderr.ErrInvalid
	}
	return t, nil
}
