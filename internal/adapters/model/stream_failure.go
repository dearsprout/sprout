package model

import (
	"encoding/json"
	"strings"

	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/quota"
)

type providerFailure struct {
	Type    string `json:"type"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func decodeProviderFailure(data []byte) providerFailure {
	var envelope struct{ Error json.RawMessage }
	if json.Unmarshal(data, &envelope) == nil && len(envelope.Error) > 0 {
		data = envelope.Error
	}
	var failure providerFailure
	if err := json.Unmarshal(data, &failure); err != nil {
		// Keep any decoded type/message when a code is numeric. Gateways may
		// also return a JSON string, a plain error or a clipped response.
		if !json.Valid(data) {
			failure.Message = string(data)
		} else if len(data) > 0 && data[0] == '"' {
			_ = json.Unmarshal(data, &failure.Message)
		}
	}
	return failure
}

// Only documented error labels cross from the provider into work history.
// Messages, identifiers, parameters and unknown labels can contain user data.
func providerLabel(value string) string {
	switch value {
	case "server_error", "internal_server_error", "service_unavailable",
		"rate_limit_exceeded", "rate_limit_error", "insufficient_quota",
		"Throttling.RateQuota", "Throttling.AllocationQuota", "AllocationQuota.FreeTierOnly",
		"Arrearage", "PrepaidBillOverdue", "PostpaidBillOverdue", "BudgetLimitExceeded",
		"insufficient_balance", "credit_balance_exhausted", "billing_hard_limit_reached",
		"organization_spend_limit_exceeded", "project_spend_limit_exceeded",
		"api_key_spend_limit_exceeded", "organization_usage_limit_exceeded",
		"invalid_request_error", "invalid_api_key", "model_not_found",
		"context_length_exceeded", "content_filter", "max_output_tokens",
		"invalid_prompt", "vector_store_timeout",
		"DataInspectionFailed", "InputDataInspectionFailed", "OutputDataInspectionFailed",
		"data_inspection_failed", "input_data_inspection_failed", "output_data_inspection_failed",
		"InvalidParameter", "InvalidRequest", "BadRequest", "invalid_parameter", "invalid_request",
		"invalid_value", "invalid_type", "unsupported_parameter", "missing_required_parameter":
		return value
	}
	if quota.Exhausted(value) {
		return "insufficient_quota"
	}
	return ""
}

func streamFailure(summary string, failure providerFailure) error {
	if failure.Code == "max_output_tokens" {
		return &llm.ProtocolError{Kind: llm.TruncatedToolCall, CallIndex: -1, StopReason: "max_tokens"}
	}
	var detail strings.Builder
	detail.WriteString(summary)
	if label := providerLabel(failure.Type); label != "" {
		detail.WriteString("; type=")
		detail.WriteString(label)
	}
	if label := providerLabel(failure.Code); label != "" {
		detail.WriteString("; code=")
		detail.WriteString(label)
	}
	if quota.Exhausted(failure.Message) {
		detail.WriteString("; insufficient_quota")
	}
	return &llm.ProviderError{Label: detail.String(), Retryable: retryableProviderLabel(failure.Type) || retryableProviderLabel(failure.Code)}
}

func retryableProviderLabel(label string) bool {
	switch label {
	case "server_error", "internal_server_error", "service_unavailable", "rate_limit_exceeded", "rate_limit_error", "Throttling.RateQuota":
		return true
	}
	return false
}
