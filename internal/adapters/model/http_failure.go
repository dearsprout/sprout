package model

import (
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/quota"
)

// Error bodies can echo arbitrary inputs, credentials and proxy diagnostics.
// Project known labels and phrases only. Never copy free text into the log,
// even for malformed JSON, HTML gateways or a prefix cut inside a secret.
func httpFailure(resp *http.Response, key string) *llm.HTTPError {
	defer resp.Body.Close()
	id := safeRequestID(resp.Header.Get("x-request-id"))
	if key != "" && strings.Contains(id, key) {
		id = ""
	}
	failure := &llm.HTTPError{StatusCode: resp.StatusCode, RequestID: id, RetryAfter: retryAfter(resp.Header.Get("Retry-After"), time.Now())}
	const limit = 4096
	body, _ := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	clipped := len(body) > limit
	body = body[:min(limit, len(body))]
	label := decodeProviderFailure(body)
	var parts []string
	for _, value := range []string{providerLabel(label.Type), providerLabel(label.Code)} {
		if value != "" && (key == "" || !strings.Contains(value, key)) && (len(parts) == 0 || parts[0] != value) {
			parts = append(parts, value)
		}
	}
	lower := strings.ToLower(label.Message)
	if quota.Exhausted(lower) {
		if strings.Contains(lower, "insufficient balance") {
			parts = append(parts, "insufficient balance")
		} else {
			parts = append(parts, "insufficient_quota")
		}
	}
	for _, phrase := range []string{
		"rate limit", "too many requests", "throttling", "overloaded", "capacity", "timeout", "timed out",
		"invalid api key", "permission denied", "authentication", "invalid parameter", "invalid request", "not supported", "model not found",
		"context length", "input length", "too long", "token limit", "tool call", "function name", "content filter", "data inspection",
		"bad gateway", "service unavailable", "internal server error",
	} {
		if strings.Contains(lower, phrase) {
			parts = append(parts, phrase)
		}
	}
	if len(parts) == 0 {
		parts = append(parts, http.StatusText(resp.StatusCode))
	}
	summary := strings.Join(parts, ", ")
	if len(summary) > 157 || clipped {
		summary = summary[:min(len(summary), 157)] + "..."
	}
	failure.ResponseSummary = summary
	return failure
}
