package policy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	productsecurity "github.com/dearsprout/sprout/internal/features/safeguards"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	guard "github.com/dearsprout/sprout/internal/security/material"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
	"log/slog"
	"strings"
	"testing"
)

func TestTimingLogsCorrelateCacheAndFailureWithoutContents(t *testing.T) {
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
	defer slog.SetDefault(previous)
	ctx := guard.WithScope(telemetry.With(t.Context(), "work_id", "work-fixture", "round", 2, "attempt", 1))
	ctx = llm.WithCategory(ctx, "chat")
	s := safeService(t, nil)
	next := modelFunc(func(context.Context, llm.Request, llm.StreamSink) (runagent.Item, error) {
		return runagent.Text("model", "SECRET-ANSWER"), nil
	})
	req := llm.Request{Messages: runagent.Messages([]runagent.Item{runagent.Text("user", "SECRET-QUESTION")})}
	for range 2 {
		if _, err := (guard.GuardedModel{Next: next, Guard: testReview(s), Materials: productsecurity.Materials{}}).Complete(ctx, req, nil); err != nil {
			t.Fatal(err)
		}
	}
	broken := modelFunc(func(context.Context, llm.Request, llm.StreamSink) (runagent.Item, error) {
		return runagent.Item{}, errors.New("SECRET-ERROR")
	})
	if _, err := (guard.GuardedModel{Next: broken, Guard: testReview(s), Materials: productsecurity.Materials{}}).Complete(ctx, req, nil); err == nil {
		t.Fatal("expected failure")
	}
	upstream := modelFunc(func(context.Context, llm.Request, llm.StreamSink) (runagent.Item, error) {
		return runagent.Item{}, &llm.HTTPError{StatusCode: 429, ResponseSummary: "rate limit"}
	})
	if _, err := (guard.GuardedModel{Next: upstream, Guard: testReview(s), Materials: productsecurity.Materials{}}).Complete(ctx, req, nil); err == nil {
		t.Fatal("missing HTTP error")
	}
	if strings.Contains(log.String(), "SECRET-") {
		t.Fatal("private content logged")
	}
	provider, cacheHit, failure, diagnostic := false, false, false, false
	for _, line := range strings.Split(strings.TrimSpace(log.String()), "\n") {
		var item map[string]any
		if err := json.Unmarshal([]byte(line), &item); err != nil {
			t.Fatal(err)
		}
		if item["work_id"] != "work-fixture" || item["round"] != float64(2) || item["inference_id"] == nil || item["msg"] != "provider inference started" && item["duration_ms"] == nil {
			t.Fatal(item)
		}
		if item["msg"] == "provider inference finished" {
			provider = true
			if item["category"] != "chat" || item["calls"] != float64(1) || item["failed"] == nil || item["input_tokens"] != float64(0) || item["cached_input_tokens"] != float64(0) || item["output_tokens"] != float64(0) || item["reasoning_tokens"] != float64(0) {
				t.Fatal(item)
			}
			if item["error_kind"] == "provider_http_error" && item["http_status"] == float64(429) && item["response_summary"] == "rate limit" {
				diagnostic = true
			}
		}
		if hit, ok := item["cache_hit"].(bool); ok && hit {
			cacheHit = true
		}
		if item["stage"] == "provider" && item["error_kind"] == "failed" {
			failure = true
		}
	}
	if !provider || !cacheHit || !failure || !diagnostic {
		t.Fatal(provider, cacheHit, failure)
	}
}
