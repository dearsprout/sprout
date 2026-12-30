package builtin

import (
	"context"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/agent/retry"
	"github.com/dearsprout/sprout/internal/runtime/job/progress"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

type stepOptions struct {
	Retries    retry.RetryPolicy
	RetryState *retry.RetryState
	Timeout    time.Duration
	Backoff    time.Duration
	retryObserver
}

// retryObserver records attempts and reserves retries against the durable cursor.
type retryObserver interface {
	Observe(retry.StepObservation)
	CanRetry(error) bool
	BeforeRetry(context.Context) error
	OnExhausted(context.Context) error
}

// runStep retries only a recoverable model operation within the caller's policy. The caller
// owns durable checkpoints and must never pass a side-effecting tool operation.
func runStep[T any](ctx context.Context, opts stepOptions, run func(context.Context) (T, error)) (T, error) {
	var result T
	var err error
	state := opts.RetryState
	if state == nil {
		state = &retry.RetryState{}
	}
	if !state.Valid() || !opts.Retries.Valid() {
		return result, errors.New("invalid model recovery policy or state")
	}
	if state.Exhausted != "" {
		return result, &retry.RetryExhausted{Class: state.Exhausted, Used: state.Used[state.Exhausted], Limit: opts.Retries[state.Exhausted], Cause: errors.New("saved recovery budget exhausted")}
	}
	prior := 0
	for _, n := range state.Used {
		prior += n
	}
	for attempt := 1; ; attempt++ {
		if err = ctx.Err(); err != nil {
			return result, err
		}
		child, cancel := context.WithCancel(ctx)
		if opts.Timeout > 0 {
			cancel()
			child, cancel = context.WithTimeout(ctx, opts.Timeout)
		}
		started := time.Now()
		a := progress.Inference(ctx)
		a.Try = prior + attempt
		child = progress.WithAttempt(child, a)
		result, err = run(child)
		cancel()
		observation := retry.StepObservation{Attempt: attempt, DurationMS: time.Since(started).Milliseconds()}
		if v, ok := any(result).(llm.Response); ok {
			observation.InputTokens = v.Usage.InputTokens
			observation.OutputTokens = v.Usage.OutputTokens
			observation.CachedInputTokens = v.Usage.CachedInputTokens
			observation.ReasoningTokens = v.Usage.ReasoningTokens
		}
		retryable := false
		class := retry.RetryProvider
		var httpErr *llm.HTTPError
		if err != nil {
			observation.ErrorKind = "model_error"
			var protocolErr *llm.ProtocolError
			var temporary interface{ Temporary() bool }
			var timeout interface{ Timeout() bool }
			switch {
			case errors.Is(err, context.Canceled):
				observation.ErrorKind = "cancelled"
			case errors.Is(err, context.DeadlineExceeded):
				observation.ErrorKind = "timeout"
				retryable = true
			case errors.As(err, &httpErr):
				observation.RequestID = httpErr.RequestID
				observation.HTTPStatus, observation.ResponseSummary = httpErr.StatusCode, httpErr.ResponseSummary
				retryable = httpErr.Temporary()
				if httpErr.StatusCode == 429 {
					observation.ErrorKind = "rate_limit"
				} else {
					observation.ErrorKind = "http_error"
				}
			case errors.As(err, &protocolErr):
				class = retry.RetryProtocol
				switch protocolErr.Kind {
				case llm.TruncatedToolCall:
					class = retry.RetryOutputLimit
				case llm.ThinkingOnly:
					class = retry.RetryThinkingOnly
				}
				observation.ErrorKind = string(protocolErr.Kind)
				observation.RequestID = protocolErr.RequestID
				if protocolErr.CallIndex >= 0 {
					index := protocolErr.CallIndex
					observation.CallIndex = &index
				}
				observation.FinishReason = string(protocolErr.StopReason)
				retryable = protocolErr.Temporary()
			case errors.As(err, &timeout) && timeout.Timeout():
				observation.ErrorKind = "timeout"
				retryable = true
			case errors.As(err, &temporary):
				retryable = temporary.Temporary()
			}
			if terminal := retry.TerminalFailure(err); terminal != nil {
				observation.ErrorKind = terminal.Error()
				err = terminal
				retryable = false
			}
		}
		if opts.retryObserver != nil {
			opts.Observe(observation)
		}
		if err == nil || !retryable || ctx.Err() != nil {
			return result, err
		}
		if opts.retryObserver != nil && !opts.CanRetry(err) {
			return result, err
		}
		limit := opts.Retries[class]
		if state.Used[class] >= limit {
			state.Exhausted = class
			if opts.retryObserver != nil {
				if saveErr := opts.OnExhausted(ctx); saveErr != nil {
					return result, saveErr
				}
			}
			return result, &retry.RetryExhausted{Class: class, Used: state.Used[class], Limit: limit, Cause: err}
		}
		delay := opts.Backoff
		if delay <= 0 {
			delay = 250 * time.Millisecond
		}
		if httpErr != nil {
			delay = max(delay, httpErr.RetryAfter)
		}
		until := time.Now().Add(delay).UTC()
		telemetry.Logger(ctx).InfoContext(ctx, "inference retry scheduled", "inference_id", a.ID, "step", a.Step, "attempt", a.Try, "reason", observation.ErrorKind, "resume_at", until)
		wait := progress.Begin(ctx, progress.Step{Kind: progress.Retry, Role: a.Role, Retry: a.Try, Reason: observation.ErrorKind, Resume: until})
		timer := time.NewTimer(max(0, time.Until(until)))
		select {
		case <-ctx.Done():
			timer.Stop()
			wait.End()
			return result, ctx.Err()
		case <-timer.C:
		}
		wait.End()
		if err = ctx.Err(); err != nil {
			return result, err
		}
		if state.Used == nil {
			state.Used = make(map[retry.RetryClass]int)
		}
		state.Used[class]++
		state.Last = class
		if opts.retryObserver != nil {
			if err = opts.BeforeRetry(ctx); err != nil {
				return result, err
			}
		}
	}
}
