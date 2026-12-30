package model

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/llm"
)

func TestProviderQuotaProjection(t *testing.T) {
	for _, tc := range []struct {
		status           int
		body             string
		quota, temporary bool
	}{
		{429, `{"error":{"type":"insufficient_quota","message":"Exceeded current quota. PRIVATE"}}`, true, false},
		{429, `{"error":{"type":"rate_limit_error","code":"credit_balance_exhausted"}}`, true, false},
		{429, `{"error":{"code":"project_spend_limit_exceeded"}}`, true, false},
		{429, `{"code":"Throttling.AllocationQuota"}`, true, false},
		{429, `{"code":"BudgetLimitExceeded"}`, true, false},
		{402, `{"code":"Arrearage"}`, true, false},
		{402, `{"error":{"code":402,"message":"Insufficient balance, PRIVATE"}}`, true, false},
		{402, `{"error":{"message":"账户欠费，余额不足 PRIVATE"}}`, true, false},
		{429, `{"error":"额度已用尽 PRIVATE"}`, true, false},
		{429, `{"error":{"code":"PRIVATE_quota_exceeded"}}`, true, false},
		{429, `{"error":{"code":"rate_limit_exceeded","message":"Rate limit exceeded"}}`, false, true},
		{429, `{"code":"Throttling.RateQuota","message":"Requests rate limit exceeded."}`, false, true},
		{402, `{"error":{"message":"PRIVATE"}}`, false, false},
		{429, `{"error":{"message":"per minute request quota, retry later"}}`, false, true},
		{408, `{"error":{"code":"insufficient_quota"}}`, false, true},
		{503, `{"error":{"code":"insufficient_quota"}}`, false, true},
	} {
		got := httpFailure(&http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, "")
		if got.QuotaExhausted() != tc.quota || got.Temporary() != tc.temporary || strings.Contains(got.ResponseSummary, "PRIVATE") {
			t.Fatalf("%d %s: summary=%q quota=%v temporary=%v", tc.status, tc.body, got.ResponseSummary, got.QuotaExhausted(), got.Temporary())
		}
	}
	if retryAfter("9999999999999999999999999999", time.Now()) <= time.Minute {
		t.Fatal("overflowing Retry-After lost its wait")
	}
}

func TestInBandQuotaDoesNotLeakProviderMessage(t *testing.T) {
	for _, read := range []func() (llm.Response, error){
		func() (llm.Response, error) {
			return readChatStream(strings.NewReader("data: "+`{"error":{"type":"rate_limit_exceeded","code":"Arrearage","message":"PRIVATE"}}`+"\n\n"), nil)
		},
		func() (llm.Response, error) {
			return readResponsesStream(strings.NewReader("data: "+`{"type":"error","code":"server_error","message":"余额不足 PRIVATE"}`+"\n\n"), nil)
		},
		func() (llm.Response, error) {
			return readResponsesStream(strings.NewReader("data: "+`{"type":"error","error":{"code":"insufficient_quota","message":"PRIVATE"}}`+"\n\n"), nil)
		},
		func() (llm.Response, error) {
			return decodeResponses(strings.NewReader(`{"status":"failed","error":{"code":"insufficient_quota","message":"PRIVATE"}}`))
		},
	} {
		_, err := read()
		var provider *llm.ProviderError
		if !errors.As(err, &provider) || !provider.QuotaExhausted() || provider.Temporary() || strings.Contains(provider.Label, "PRIVATE") {
			t.Fatalf("provider=%+v err=%v", provider, err)
		}
	}
}

func TestProviderFailureSummaryNeverEchoesInputs(t *testing.T) {
	const key = "sk-SECRET-secret"
	for _, tc := range []struct{ body, want string }{
		{`{"error":{"code":"rate_limit_exceeded","message":"Too many requests. API_KEY=sk-SECRET-secret Bearer PRIVATE"}}`, "rate_limit_exceeded, too many requests"},
		{`{"error":{"code":"sk-SECRET-secret","type":"PRIVATE","message":"your input was SECRET"}}`, "Too Many Requests"},
		{"<html>Bad gateway PRIVATE " + strings.Repeat(key, 500), "bad gateway..."},
		{"Authorization: Bearer PRIVATE", "Too Many Requests"},
	} {
		h := http.Header{}
		h.Set("X-Request-Id", key)
		err := httpFailure(&http.Response{StatusCode: 429, Header: h, Body: io.NopCloser(strings.NewReader(tc.body))}, key)
		if err.RequestID != "" || err.StatusCode != 429 || err.ResponseSummary != tc.want || len(err.ResponseSummary) > 160 {
			t.Fatal(err.ResponseSummary)
		}
	}
}

func TestBadRequestRetainsOnlyRecognizedProviderLabels(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"error":{"type":"DataInspectionFailed","code":"data_inspection_failed","message":"PRIVATE INPUT","param":"PRIVATE"}}`, "DataInspectionFailed, data_inspection_failed"},
		{`{"code":"InputDataInspectionFailed","message":"PRIVATE INPUT"}`, "InputDataInspectionFailed"},
		{`{"error":{"type":"InvalidParameter","code":"InvalidParameter","message":"PRIVATE"}}`, "InvalidParameter"},
		{`{"error":{"type":"Bearer SECRET","code":"PRIVATE","message":"PRIVATE"}}`, "Bad Request"},
	} {
		got := httpFailure(&http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(tc.body))}, "SECRET")
		if got.ResponseSummary != tc.want || got.StatusCode != 400 || got.Temporary() {
			t.Fatal(got.ResponseSummary)
		}
	}
}
