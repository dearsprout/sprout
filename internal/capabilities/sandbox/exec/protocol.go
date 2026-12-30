package exec

import (
	"errors"
)

var (
	ErrInvalid          = errors.New("invalid process request")
	ErrNotFound         = errors.New("process not found")
	ErrConflict         = errors.New("process request conflicts with recorded action")
	ErrUnavailable      = errors.New("isolated process host is unavailable")
	ErrBusy             = errors.New("process host capacity reached")
	ErrInputClosed      = errors.New("process input is closed")
	ErrCompletionQueued = errors.New("terminal result is queued for automatic delivery")
	ErrRunning          = errors.New("process is still running")
)

type Result struct {
	SessionID           string         `json:"sessionId"`
	Status              string         `json:"status"`
	Cwd                 string         `json:"cwd"`
	Stdout              string         `json:"stdout"`
	Stderr              string         `json:"stderr"`
	ExitCode            *int           `json:"exitCode"`
	ExitSignal          string         `json:"exitSignal"`
	FailureKind         string         `json:"failureKind"`
	DurationMS          int64          `json:"durationMs"`
	Truncated           bool           `json:"truncated"`
	BackgroundedAfterMS *int           `json:"backgroundedAfterMs,omitempty"`
	Resources           *ResourceUsage `json:"resources,omitempty"`
	// Versioned host observations used by the model wire adapter. Older
	// records omit these, preserving their original completion hash.
	CoreDumped   *bool   `json:"coreDumped,omitempty"`
	SignalNumber *int    `json:"signalNumber,omitempty"`
	OutputTail   *string `json:"outputTail,omitempty"`
	OutputChars  *int    `json:"outputChars,omitempty"`
}
