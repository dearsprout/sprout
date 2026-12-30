package builtin

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/agent/retry"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/llm/llmtest"
)

func TestProviderRefusalSkipsWaitAndRetryReservation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cause  error
		reason string
	}{
		{"quota", &llm.HTTPError{StatusCode: 429, ResponseSummary: "insufficient_quota, quota"}, "quota_exhausted"},
		{"quota before delay", &llm.HTTPError{StatusCode: 429, ResponseSummary: "insufficient_quota", RetryAfter: time.Hour}, "quota_exhausted"},
		{"balance", &llm.HTTPError{StatusCode: 402, ResponseSummary: "Insufficient Balance"}, "quota_exhausted"},
		{"stream", &llm.ProviderError{Label: "type=rate_limit_error; code=insufficient_quota", Retryable: true}, "quota_exhausted"},
		{"rate limit", &llm.HTTPError{StatusCode: 429, RetryAfter: time.Minute + time.Nanosecond}, "retry_after_exceeded"},
		{"unavailable", &llm.HTTPError{StatusCode: 503, RetryAfter: 24 * time.Hour}, "retry_after_exceeded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var seen []retry.StepObservation
				state := retry.RetryState{}
				started := time.Now()
				_, err := runStep(t.Context(), stepOptions{
					Retries: retry.RetryPolicy{retry.RetryProvider: 2}, RetryState: &state,
					retryObserver: &observer{record: func(o retry.StepObservation) { seen = append(seen, o) }},
				}, func(context.Context) (int, error) { return 0, tc.cause })
				var temporary interface{ Temporary() bool }
				if !errors.Is(err, tc.cause) || !errors.As(err, &temporary) || temporary.Temporary() ||
					err.Error() != tc.reason || time.Since(started) != 0 ||
					len(seen) != 1 || seen[0].ErrorKind != tc.reason || len(state.Used) != 0 || state.Exhausted != "" {
					t.Fatalf("err=%v elapsed=%v seen=%+v state=%+v", err, time.Since(started), seen, state)
				}
			})
		})
	}
}

func TestRateLimitHonorsRetryAfterThroughOneMinute(t *testing.T) {
	for _, wait := range []time.Duration{3 * time.Second, time.Minute} {
		synctest.Test(t, func(t *testing.T) {
			started := time.Now()
			calls := 0
			_, err := runStep(t.Context(), stepOptions{Retries: retry.RetryPolicy{retry.RetryProvider: 1}}, func(context.Context) (int, error) {
				calls++
				if calls == 1 {
					return 0, &llm.HTTPError{StatusCode: 429, ResponseSummary: "rate_limit_exceeded", RetryAfter: wait}
				}
				return 1, nil
			})
			if err != nil || calls != 2 || time.Since(started) != wait {
				t.Fatalf("wait=%v elapsed=%v calls=%d err=%v", wait, time.Since(started), calls, err)
			}
		})
	}
}

func TestStepRetriesOnlyRecoverableFailure(t *testing.T) {
	for _, tc := range []struct {
		name     string
		err      error
		attempts int
	}{{"timeout", context.DeadlineExceeded, 2}, {"rate_limit", &llm.HTTPError{StatusCode: 429, RequestID: "test", ResponseSummary: "rate limit"}, 2}, {"upstream", &llm.HTTPError{StatusCode: 503}, 2}, {"auth", &llm.HTTPError{StatusCode: 401}, 1}, {"invalid", errors.New("bad JSON"), 1}, {"cancelled", context.Canceled, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			seen := []retry.StepObservation{}
			_, err := runStep(t.Context(), stepOptions{Retries: retry.RetryPolicy{retry.RetryProvider: 1, retry.RetryProtocol: 1}, Backoff: time.Nanosecond, retryObserver: &observer{record: func(o retry.StepObservation) { seen = append(seen, o) }}}, func(context.Context) (int, error) { calls++; return 0, tc.err })
			if tc.name == "rate_limit" && (seen[0].HTTPStatus != 429 || seen[0].ResponseSummary != "rate limit") {
				t.Fatal(seen)
			}
			if !errors.Is(err, tc.err) || calls != tc.attempts || len(seen) != calls {
				t.Fatal(calls, seen, err)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	calls := 0
	_, err := runStep(ctx, stepOptions{}, func(context.Context) (int, error) { calls++; return 1, nil })
	if !errors.Is(err, context.Canceled) || calls != 0 {
		t.Fatal("cancelled parent retried")
	}
}

func TestStepRetryAdmissionAndPersistence(t *testing.T) {
	failure := &llm.ProtocolError{Kind: llm.MissingCallID, CallIndex: 2, StopReason: "tool_calls", RequestID: "request-1"}
	persist := errors.New("checkpoint unavailable")
	for _, tc := range []struct {
		name                        string
		allowed                     bool
		persistErr                  error
		wantCalls, wantReservations int
	}{
		{"admitted", true, nil, 2, 1}, {"visible output", false, nil, 1, 0}, {"storage failure", true, persist, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls, reservations := 0, 0
			_, err := runStep(t.Context(), stepOptions{Retries: retry.RetryPolicy{retry.RetryProvider: 1, retry.RetryProtocol: 1}, Backoff: time.Nanosecond,
				retryObserver: &observer{allowed: func(error) bool { return tc.allowed },
					persist: func(context.Context) error { reservations++; return tc.persistErr },
					record: func(o retry.StepObservation) {
						if o.ErrorKind != "missing_call_id" || o.CallIndex == nil || *o.CallIndex != 2 || o.RequestID != "request-1" {
							t.Fatalf("observation=%+v", o)
						}
					}},
			}, func(context.Context) (int, error) {
				calls++
				if calls == 2 && reservations != 1 {
					t.Fatal("retry was not reserved")
				}
				return 0, failure
			})
			want := error(failure)
			if tc.persistErr != nil {
				want = tc.persistErr
			}
			if calls != tc.wantCalls || reservations != tc.wantReservations || !errors.Is(err, want) {
				t.Fatalf("calls=%d reserved=%d err=%v", calls, reservations, err)
			}
		})
	}
}

type observer struct {
	record    func(retry.StepObservation)
	exhausted func(context.Context) error
	persist   func(context.Context) error
	allowed   func(error) bool
}

func (o *observer) Observe(m retry.StepObservation) {
	if o.record != nil {
		o.record(m)
	}
}
func (o *observer) CanRetry(e error) bool { return o.allowed == nil || o.allowed(e) }
func (o *observer) BeforeRetry(ctx context.Context) error {
	if o.persist != nil {
		return o.persist(ctx)
	}
	return nil
}
func (o *observer) OnExhausted(ctx context.Context) error {
	if o.exhausted != nil {
		return o.exhausted(ctx)
	}
	return nil
}

func TestThinkingRetryAndModelSwitch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ok := llmtest.Reply{Response: llm.Response{Message: llm.Assistant("ok")}}
		p := &llmtest.Script{Replies: []llmtest.Reply{{Err: context.DeadlineExceeded}, ok, ok}}
		client, err := llm.NewClient(map[string]llm.ProviderRegistration{"p": {Provider: p, Models: []llm.ModelSpec{
			{Name: "primary"}, {Name: "backup", Thinking: []llm.ThinkingMode{llm.ThinkingDisabled}},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		ctx := client.Pin(t.Context())
		q := llm.Request{Model: "p/primary", Thinking: llm.ThinkingDisabled}
		_, err = runStep(ctx, stepOptions{Retries: retry.RetryPolicy{retry.RetryProvider: 1}}, func(c context.Context) (llm.Response, error) {
			return client.Complete(c, q, nil)
		})
		if err != nil {
			t.Fatal(err)
		}
		q.Model = "p/backup"
		if _, err = client.Complete(ctx, q, nil); err != nil || len(p.Requests) != 3 || p.Requests[0].Thinking != llm.ThinkingDefault || p.Requests[1].Thinking != llm.ThinkingDefault || p.Requests[2].Thinking != llm.ThinkingDisabled {
			t.Fatal(err, p.Requests)
		}
	})
}
