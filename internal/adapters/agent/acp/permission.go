package acp

import (
	"context"
	"encoding/json"

	"github.com/dearsprout/sprout/internal/runtime/engine/external"
)

type permission struct{ allow, reject string }

func (t *thread) permission(ctx context.Context, f frame, emit func(external.Event) error) error {
	var p struct {
		SessionID string
		Options   []struct{ Kind, OptionID string }
		ToolCall  struct {
			Kind, Title string
			RawInput    json.RawMessage
		}
	}
	if json.Unmarshal(f.Params, &p) != nil || string(f.ID) == "null" {
		return external.Other
	}
	id := string(f.ID)
	var request permission
	for _, v := range p.Options {
		switch v.Kind {
		case "allow_once":
			request.allow = v.OptionID
		case "reject_once":
			request.reject = v.OptionID
		}
	}
	t.mu.Lock()
	_, duplicate := t.requests[id]
	if !duplicate {
		t.requests[id] = request
	}
	t.mu.Unlock()
	if duplicate {
		return external.Other
	}
	call := p.ToolCall
	if t.profile == Antigravity || p.SessionID != t.remote || request.allow == "" || call.Title == "" || len(call.RawInput) == 0 || call.RawInput[0] != '{' {
		return t.Answer(ctx, id, external.Deny)
	}
	// Never promote a display label to a Sprout tool name. Only the MCP
	// listener can dispatch a Sprout tool. The host authorizes native calls.
	op := external.Operation{Name: "acp." + call.Kind, Target: call.Title, Summary: call.Title, Arguments: call.RawInput}
	return emit(external.Event{Kind: external.Permission, RequestID: id, Operation: op})
}

func (t *thread) Answer(ctx context.Context, id string, decision external.Decision) error {
	t.mu.Lock()
	req, ok := t.requests[id]
	delete(t.requests, id)
	t.mu.Unlock()
	if !ok {
		return external.Other
	}
	choice := req.reject
	if decision == external.AllowOnce {
		choice = req.allow
	}
	outcome := object{"outcome": "cancelled"}
	if choice != "" {
		outcome = object{"outcome": "selected", "optionId": choice}
	}
	return t.Send(ctx, object{"jsonrpc": "2.0", "id": json.RawMessage(id), "result": object{"outcome": outcome}})
}
