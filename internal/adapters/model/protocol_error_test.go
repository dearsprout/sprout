package model

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/runtime/llm"
)

func TestToolIdentityErrorsRejectEntireReply(t *testing.T) {
	valid := llm.ToolCall{ID: "c1", Name: "artifact.write", Arguments: `{"private":"do not log"}`}
	for _, tc := range []struct {
		name  string
		calls []llm.ToolCall
		kind  llm.ProtocolErrorKind
		index int
	}{
		{"missing name", []llm.ToolCall{{ID: "c1", Name: "  "}}, llm.MissingToolName, 0},
		{"missing id", []llm.ToolCall{{Name: "artifact.write"}}, llm.MissingCallID, 0},
		{"duplicate id", []llm.ToolCall{valid, valid}, llm.DuplicateCallID, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply, err := checkChat(llm.Response{Message: llm.Assistant("private reply", tc.calls...)}, "tool_calls")
			var p *llm.ProtocolError
			if !errors.As(err, &p) || p.Kind != tc.kind || p.CallIndex != tc.index || p.StopReason != "tool_use" || !p.Temporary() {
				t.Fatalf("error=%#v", err)
			}
			if len(reply.Message.Calls()) != 0 || reply.Message.Text() != "" || strings.Contains(err.Error(), "private") {
				t.Fatalf("partial or private data escaped: %+v %v", reply, err)
			}
		})
	}
}

func TestProtocolTerminationAndDecodeFailures(t *testing.T) {
	const call = `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"artifact.write","arguments":"{}"}}]}}]}` + "\n\n"
	for _, tc := range []struct {
		name, wire string
		response   bool
		kind       llm.ProtocolErrorKind
	}{
		{"chat eof", call, false, llm.IncompleteStream},
		{"done without finish", call + "data: [DONE]\n\n", false, llm.IncompleteStream},
		{"empty done", "data: [DONE]\n\n", false, llm.IncompleteStream},
		{"malformed chat", "data: {broken private\n\n", false, llm.MalformedResponse},
		{"responses eof", `data: {"type":"response.output_item.done","item":{"id":"i1"}}` + "\n\n", true, llm.IncompleteStream},
		{"malformed responses", "data: {broken private\n\n", true, llm.MalformedResponse},
		{"responses missing id", `data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"function_call","name":"artifact.write","arguments":"{}"}]}}` + "\n\n", true, llm.MissingCallID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			read := readChatStream
			if tc.response {
				read = readResponsesStream
			}
			reply, err := read(strings.NewReader(tc.wire), nil)
			var p *llm.ProtocolError
			if !errors.As(err, &p) || p.Kind != tc.kind || len(reply.Message.Calls()) != 0 || strings.Contains(err.Error(), "private") {
				t.Fatalf("reply=%+v error=%v", reply, err)
			}
		})
	}
	// A real finish reason is sufficient; no synthetic [DONE] is required.
	reply, err := readChatStream(strings.NewReader(call+`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n"), nil)
	if err != nil || len(reply.Message.Calls()) != 1 {
		t.Fatalf("complete tool result rejected: %+v %v", reply, err)
	}
}

func TestProtocolDiagnosticsIncludeOnlySafeRequestMetadata(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Request-ID", "request-fixture-123")
		fmt.Fprint(w, `{"choices":[{"finish_reason":"tool_calls","message":{"tool_calls":[{"id":"c1","function":{"arguments":"private"}}]}}]}`)
	}))
	defer server.Close()
	_, err := New(Config{Endpoint: server.URL, Model: "fixture"}).Complete(t.Context(), llm.Request{}, nil)
	var p *llm.ProtocolError
	if !errors.As(err, &p) || p.RequestID != "request-fixture-123" || p.Kind != llm.MissingToolName {
		t.Fatal(err)
	}
	if safeRequestID("private\nbody") != "" || safeRequestID(strings.Repeat("x", 129)) != "" || safeFinishReason("private reason") != "unknown" {
		t.Fatal("unsafe diagnostics")
	}
}

type stoppedStream struct{ err error }

func (r stoppedStream) Read([]byte) (int, error) { return 0, r.err }

func TestProtocolStreamPreservesCancellation(t *testing.T) {
	for _, read := range []func(io.Reader, llm.StreamSink) (llm.Response, error){readChatStream, readResponsesStream} {
		for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
			_, err := read(stoppedStream{fmt.Errorf("transport: %w", cause)}, nil)
			var protocol *llm.ProtocolError
			if !errors.Is(err, cause) || errors.As(err, &protocol) {
				t.Fatalf("misclassified stream end: %T %v", err, err)
			}
		}
	}
}
