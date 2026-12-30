package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/agent/retry"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

func TestClassifiedRecoveryPersistsExhaustionAndDoesNotResetOnResume(t *testing.T) {
	state := retry.RetryState{}
	policy := retry.RetryPolicy{retry.RetryProvider: 2, retry.RetryProtocol: 1}
	failures := []error{&llm.HTTPError{StatusCode: 503}, &llm.ProtocolError{Kind: llm.MissingToolName}, &llm.HTTPError{StatusCode: 503}, &llm.ProtocolError{Kind: llm.MissingToolName}}
	calls, saves := 0, 0
	var saved []byte
	persist := func(context.Context) error { saves++; var err error; saved, err = json.Marshal(state); return err }
	_, err := runStep(t.Context(), stepOptions{Retries: policy, RetryState: &state, Backoff: time.Nanosecond, retryObserver: &observer{persist: persist, exhausted: persist}}, func(context.Context) (int, error) {
		if calls > 0 && saves != calls {
			t.Fatal("request preceded its durable reservation")
		}
		failure := failures[calls]
		calls++
		return 0, failure
	})
	var exhausted *retry.RetryExhausted
	if !errors.As(err, &exhausted) || exhausted.Class != retry.RetryProtocol || calls != 4 || saves != 4 || state.Used[retry.RetryProvider] != 2 {
		t.Fatalf("state=%+v calls=%d err=%v", state, calls, err)
	}
	var restored retry.RetryState
	if err := json.Unmarshal(saved, &restored); err != nil {
		t.Fatal(err)
	}
	_, err = runStep(t.Context(), stepOptions{Retries: policy, RetryState: &restored}, func(context.Context) (int, error) {
		t.Fatal("exhausted inference replayed after restart")
		return 0, nil
	})
	if !errors.As(err, &exhausted) {
		t.Fatal(err)
	}
}

func TestNoRecoveryPolicyDoesNotInventAllowance(t *testing.T) {
	calls := 0
	_, err := runStep(t.Context(), stepOptions{}, func(context.Context) (int, error) { calls++; return 0, &llm.HTTPError{StatusCode: 503} })
	var exhausted *retry.RetryExhausted
	if calls != 1 || !errors.As(err, &exhausted) || exhausted.Limit != 0 {
		t.Fatal(calls, err)
	}
}
