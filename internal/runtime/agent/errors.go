package agent

import (
	"errors"

	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/record"
)

var (
	ErrBudget    = errors.New("execution budget exceeded")
	ErrReview    = errors.New("review rejected")
	ErrUncertain = tool.ErrUncertain
	ErrContract  = errors.New("run definition changed")
	ErrInput     = record.ErrInputPending
)

type PersistenceError struct{ Cause error }

func (e *PersistenceError) Error() string { return e.Cause.Error() }
func (e *PersistenceError) Unwrap() error { return e.Cause }

type StreamError struct{ Cause error }

func (e *StreamError) Error() string { return e.Cause.Error() }
func (e *StreamError) Unwrap() error { return e.Cause }

type OutputError struct{ Hint string }

func (e *OutputError) Error() string { return "invalid output: " + e.Hint }
