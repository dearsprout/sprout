package observer

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

// WithRole shares the same read-only research implementation and grants.
// The caller owns the checkpoint, role and usage category.
func (r Service) WithRole(name string) *Service {
	r.role = name
	return &r
}
func (r *Service) roleName() string {
	if r.role == "" {
		return proactivitydata.WorkKind
	}
	return r.role
}
func (r *Service) Stage(ctx context.Context, name string) context.Context {
	return llm.WithCategory(ctx, r.roleName()+"."+name)
}

func observationTask(ctx context.Context, model, system string, input runagent.Item) observation.Task {
	t := observation.Task{Model: model, Prompt: system, Input: []runagent.Item{input}}
	_, phase, _ := strings.Cut(llm.Category(ctx), ".")
	switch phase {
	case "local-query", "capability-query", "capability-read",
		"research-select", "public-summary":
		t.Thinking = llm.ThinkingDisabled
	}
	return t
}

// Keep the entire draft and its references together within the runtime's
// untrusted input boundary, including the independent delivery review.
type quotedInput struct{ value any }

func packetInput(packet proactivitydata.Packet, input any) any {
	if len(packet.Apps) > 0 || packet.FollowupGuidance != "" {
		return quotedInput{input}
	}
	return input
}

func observationMessage(input any) (runagent.Item, error) {
	_, quoted := input.(publicMaterial)
	if data, ok := input.(quotedInput); ok {
		input, quoted = data.value, true
	}
	body, err := json.Marshal(input)
	return runagent.Text("user", string(body)).WithQuoted(quoted), err
}

type ObservedCalls struct {
	Count  int             `json:"count"`
	Digest string          `json:"digest"`
	Raw    json.RawMessage `json:"raw,omitempty"`
}

// A completed but malformed response is still an observation. Checkpoint it
// once; it must not trigger a repeated model draw or erase another valid group.
func (r *Service) ObserveJSON(ctx context.Context, model, system string, input any) (json.RawMessage, string, string, *ObservedCalls, error) {
	message, err := observationMessage(input)
	if err != nil {
		return nil, "", "", nil, err
	}
	ctx = telemetry.With(ctx, "input_bytes", len(message.Text()))
	reply, err := r.Observe(ctx, r.roleName(), observationTask(ctx, model, system, message))
	if err != nil {
		return nil, "", "", nil, err
	}
	var calls *ObservedCalls
	if len(reply.Message.Calls()) > 0 {
		encoded, err := json.Marshal(reply.Message.Calls())
		if err != nil {
			return nil, "", "", nil, err
		}
		calls = &ObservedCalls{Count: len(reply.Message.Calls()), Digest: proactivitydata.Digest(string(encoded))}
		if len(encoded) <= 96000 {
			calls.Raw = encoded
		}
	}
	if len(reply.Message.Text()) > 96000 {
		return json.RawMessage("null"), "oversized response digest: " + proactivitydata.Digest(reply.Message.Text()), "response_limit", calls, nil
	}
	if len(reply.Message.Calls()) > 0 {
		return json.RawMessage("null"), reply.Message.Text(), "unexpected_tool_calls", calls, nil
	}
	value := strings.TrimSpace(reply.Message.Text())
	if strings.HasPrefix(value, "```json\n") && strings.HasSuffix(value, "```") {
		value = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(value, "```json\n"), "```"))
	}
	if !json.Valid([]byte(value)) {
		return json.RawMessage("null"), reply.Message.Text(), "malformed_json", calls, nil
	}
	return json.RawMessage(value), reply.Message.Text(), "", calls, nil
}

func (r *Service) BoundedJSON(ctx context.Context, model, system string, input, output any, budget time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	return r.GenerateJSON(ctx, model, system, input, output)
}

// The runner applies the captured role's timeout to each inference. Callers
// with a shorter workflow deadline can additionally constrain the parent.
func (r *Service) GenerateJSON(ctx context.Context, model, system string, input, output any) error {
	message, err := observationMessage(input)
	if err != nil {
		return err
	}
	ctx = telemetry.With(ctx, "input_bytes", len(message.Text()))
	reply, err := r.Observe(ctx, r.roleName(), observationTask(ctx, model, system, message))
	if err != nil {
		return err
	}
	if len(reply.Message.Calls()) != 0 || len(reply.Message.Text()) > 96_000 {
		return recorderr.ErrInvalid
	}
	value := strings.TrimSpace(reply.Message.Text())
	if strings.HasPrefix(value, "```json\n") && strings.HasSuffix(value, "```") {
		value = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(value, "```json\n"), "```"))
	}
	return json.Unmarshal([]byte(value), output)
}
