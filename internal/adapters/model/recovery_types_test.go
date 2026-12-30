package model

import (
	"errors"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"strings"
	"testing"
)

func TestRecoveryTypesAcrossProtocols(t *testing.T) {
	for _, tc := range []struct {
		name, wire        string
		responses, stream bool
		kind              llm.ProtocolErrorKind
	}{
		{"chat length", `{"choices":[{"finish_reason":"length","message":{"content":"truncated","tool_calls":[{"id":"c","function":{"name":"unsafe","arguments":"{"}}]}}]}`, false, false, llm.TruncatedToolCall},
		{"chat thinking", `{"choices":[{"finish_reason":"stop","message":{"reasoning_content":"private thought"}}]}`, false, false, llm.ThinkingOnly},
		{"responses length", `{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}`, true, false, llm.TruncatedToolCall},
		{"responses thinking", `{"status":"completed","output":[{"type":"reasoning","encrypted_content":"private"}]}`, true, false, llm.ThinkingOnly},
		{"responses stream length", "data: {\"type\":\"response.incomplete\",\"response\":{\"incomplete_details\":{\"reason\":\"max_output_tokens\"}}}\n\n", true, true, llm.TruncatedToolCall},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var result llm.Response
			var err error
			if tc.stream {
				result, err = readResponsesStream(strings.NewReader(tc.wire), nil)
			} else if tc.responses {
				result, err = decodeResponses(strings.NewReader(tc.wire))
			} else {
				result, err = decodeChat(strings.NewReader(tc.wire))
			}
			var protocol *llm.ProtocolError
			if !errors.As(err, &protocol) || protocol.Kind != tc.kind || len(result.Message.Calls()) != 0 || result.Message.Text() != "" || result.Message.Reasoning() != "" || strings.Contains(err.Error(), "private") {
				t.Fatalf("result=%+v err=%v", result, err)
			}
		})
	}
}

func TestProviderStreamErrorRetryability(t *testing.T) {
	for _, tc := range []struct {
		label string
		retry bool
	}{{"server_error", true}, {"rate_limit_exceeded", true}, {"invalid_api_key", false}, {"insufficient_quota", false}, {"private-provider-message", false}} {
		err := streamFailure("upstream failed", providerFailure{Code: tc.label})
		var provider *llm.ProviderError
		if !errors.As(err, &provider) || provider.Temporary() != tc.retry || strings.Contains(err.Error(), "private-provider-message") {
			t.Fatal(tc, err)
		}
	}
}
