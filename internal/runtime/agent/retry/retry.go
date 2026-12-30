// Package retry defines inference recovery policy, persisted state and failure classification.
package retry

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/llm"
)

// RetryClass separates recovery of an unusable inference from useful agent turns.
type RetryClass string

const (
	RetryProvider     RetryClass = "provider"
	RetryProtocol     RetryClass = "protocol"
	RetryOutputLimit  RetryClass = "output_limit"
	RetryThinkingOnly RetryClass = "thinking_only"
)

// RetryPolicy is supplied by the caller. An omitted class permits no retries.
// Harness has no product-specific default limits.
type RetryPolicy map[RetryClass]int

// RetryState belongs to one logical inference and is persisted before retrying.
// Successful progress or new input starts a new state; process restarts do not.
type RetryState struct {
	Used      map[RetryClass]int `json:"used,omitempty"`
	Last      RetryClass         `json:"last,omitempty"`
	Exhausted RetryClass         `json:"exhausted,omitempty"`
}

func (s RetryState) Valid() bool {
	for class, used := range s.Used {
		if used < 0 || !validRetryClass(class) {
			return false
		}
	}
	return (s.Last == "" || validRetryClass(s.Last) && s.Used[s.Last] > 0) &&
		(s.Exhausted == "" || validRetryClass(s.Exhausted))
}

func validRetryClass(class RetryClass) bool {
	switch class {
	case RetryProvider, RetryProtocol, RetryOutputLimit, RetryThinkingOnly:
		return true
	}
	return false
}

func (p RetryPolicy) Valid() bool {
	for class, limit := range p {
		if !validRetryClass(class) || limit < 0 {
			return false
		}
	}
	return true
}

// RetryExhausted preserves the original failure for errors.Is/As and makes
// exhaustion distinguishable from success with partial tool receipts.
type RetryExhausted struct {
	Class       RetryClass
	Used, Limit int
	Cause       error
}

func (e *RetryExhausted) Error() string {
	return fmt.Sprintf("model recovery exhausted (%s, %d/%d): %v", e.Class, e.Used, e.Limit, e.Cause)
}
func (e *RetryExhausted) Unwrap() error { return e.Cause }

const (
	maxRetryAfter      = time.Minute
	QuotaExhausted     = "quota_exhausted"
	RetryAfterExceeded = "retry_after_exceeded"
)

type terminalFailure struct {
	reason string
	cause  error
}

func (e *terminalFailure) Error() string   { return e.reason }
func (e *terminalFailure) Temporary() bool { return false }
func (e *terminalFailure) Unwrap() error   { return e.cause }

// TerminalFailure returns a non-retryable failure for a terminal provider
// error, preserving its cause. Other errors return nil.
func TerminalFailure(err error) error {
	if reason := TerminalReason(err); reason != "" {
		return &terminalFailure{reason, err}
	}
	return nil
}

// TerminalReason identifies provider failures that must not be rescheduled
// by a job owner either. Keep the original error for diagnostics.
func TerminalReason(err error) string {
	if err == nil || errors.Is(err, context.Canceled) {
		return ""
	}
	var terminal *terminalFailure
	if errors.As(err, &terminal) {
		return terminal.reason
	}
	var httpErr *llm.HTTPError
	var provider interface{ QuotaExhausted() bool }
	switch {
	case errors.As(err, &httpErr):
		if httpErr.QuotaExhausted() {
			return QuotaExhausted
		}
		if httpErr.Temporary() && httpErr.RetryAfter > maxRetryAfter {
			return RetryAfterExceeded
		}
	case errors.As(err, &provider) && provider.QuotaExhausted():
		return QuotaExhausted
	}
	return ""
}

type StepObservation struct {
	InputTokens       int    `json:"inputTokens,omitempty"`
	OutputTokens      int    `json:"outputTokens,omitempty"`
	CachedInputTokens int    `json:"cachedInputTokens,omitempty"`
	ReasoningTokens   int    `json:"reasoningTokens,omitempty"`
	HTTPStatus        int    `json:"httpStatus,omitempty"`
	ResponseSummary   string `json:"responseSummary,omitempty"`
	Attempt           int    `json:"attempt"`
	DurationMS        int64  `json:"durationMs"`
	ErrorKind         string `json:"errorKind,omitempty"`
	RequestID         string `json:"requestId,omitempty"`
	CallIndex         *int   `json:"callIndex,omitempty"`
	FinishReason      string `json:"finishReason,omitempty"`
}
