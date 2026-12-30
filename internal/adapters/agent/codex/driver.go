package codex

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/engine/external"
)

type thread struct {
	*process
	id, effort string
	wireName   func(string) string
	mu         sync.Mutex
	active     string
	requests   map[string]string
	usage      tokens
	reset      int64
}

// 0.180.0 applies baseInstructions and the current MCP configuration on
// thread/resume in a new process. additionalContext persists in the rollout.
func (Driver) ReplacesInstructions() bool { return true }

func (d Driver) Open(ctx context.Context, s external.ThreadSpec) (external.Thread, error) {
	s.Opening("initialize")
	p, err := d.start(ctx, s.Tools.Token, s.Model)
	if err != nil {
		return nil, err
	}
	t, err := p.open(ctx, s)
	if err != nil {
		p.Close()
		return nil, err
	}
	return t, nil
}

func (p *process) open(ctx context.Context, s external.ThreadSpec) (*thread, error) {
	s.Opening("account/read")
	kind, err := p.accountType(ctx)
	if err != nil {
		return nil, err
	}
	if kind == "" {
		return nil, external.NotLoggedIn
	}
	if p.only == imageTool && kind != "chatgpt" {
		return nil, external.ImageUnsupported
	}
	method := "thread/start"
	params := object{"cwd": p.Dir, "model": s.Model, "baseInstructions": s.System, "developerInstructions": "", "approvalPolicy": "never", "approvalsReviewer": "user", "sandbox": "read-only", "useSearchMcp": false}
	if s.ThreadID != "" {
		method = "thread/resume"
		params["threadId"] = s.ThreadID
		params["excludeTurns"] = true
	} else {
		params["environments"] = []any{}
		params["allowProviderModelFallback"] = false
		if s.Isolated {
			params["isolatedDynamicTools"] = true
		}
		if s.Isolated || s.Ephemeral {
			params["ephemeral"] = true
		}
	}
	s.Opening(method)
	if s.Tools.URL != "" {
		if s.Tools.Token == "" || s.Isolated {
			return nil, external.Other
		}
		params["config"] = object{"mcp_servers": object{"sprout": object{"url": s.Tools.URL, "bearer_token_env_var": "SPROUT_MCP_TOKEN", "default_tools_approval_mode": "approve", "required": true, "supports_parallel_tool_calls": true, "tool_timeout_sec": 86400}}}
	}
	var r struct {
		Thread  struct{ ID string }
		Sandbox struct {
			Type          string
			NetworkAccess bool
		}
		Model, ApprovalPolicy string
		InstructionSources    []json.RawMessage
	}
	if err = p.call(ctx, method, params, &r); err != nil {
		return nil, err
	}
	if r.Thread.ID == "" || s.ThreadID != "" && r.Thread.ID != s.ThreadID || r.Sandbox.Type != "readOnly" || r.Sandbox.NetworkAccess || r.ApprovalPolicy != "never" || len(r.InstructionSources) > 0 || r.Model != s.Model {
		return nil, external.Other
	}
	effort := string(s.Thinking)
	switch effort {
	case "default":
		effort = ""
	case "enabled":
		effort = "medium"
	case "disabled":
		effort = "none"
	}
	u := s.PreviousUsage
	return &thread{process: p, wireName: s.Tools.WireName, id: r.Thread.ID, effort: effort, requests: map[string]string{}, usage: tokens{u.InputTokens, u.CachedInputTokens, u.OutputTokens, u.ReasoningTokens}}, nil
}

func (t *thread) ID() string { return t.id }

// App-server accepts only user input here. Preserve history boundaries and
// tool identities as data, excluding reasoning, signatures and provider state.
func inputs(in external.Input) []object {
	var out []object
	text := func(s string) {
		if s != "" {
			out = append(out, object{"type": "text", "text": s})
		}
	}
	for _, m := range in.Messages {
		body := m.Text()
		if m.Role == "user" && len(in.Messages) == 1 {
			text(body)
		} else {
			item := object{"role": m.Role, "text": body}
			if calls := m.Calls(); len(calls) > 0 {
				item["calls"] = calls
			}
			if id := m.CallID(); id != "" {
				item["callId"] = id
			}
			raw, _ := json.Marshal(item)
			text(string(raw) + "\n")
		}
		for _, part := range m.Parts {
			if img := part.Image; img != nil {
				out = append(out, object{"type": "image", "url": "data:" + img.MediaType + ";base64," + base64.StdEncoding.EncodeToString(img.Data)})
			}
			if part.ToolResult != nil {
				for _, v := range part.ToolResult.Content {
					if img := v.Image; img != nil {
						out = append(out, object{"type": "image", "url": "data:" + img.MediaType + ";base64," + base64.StdEncoding.EncodeToString(img.Data)})
					}
				}
			}
		}
	}
	if len(out) == 0 {
		text("Continue.")
	}
	return out
}

func (t *thread) turnParams(input []object) object {
	return object{"threadId": t.id, "input": input, "environments": []any{}, "sandboxPolicy": object{"type": "readOnly", "networkAccess": false}, "approvalPolicy": "never", "approvalsReviewer": "user"}
}

func (t *thread) Prompt(ctx context.Context, in external.Input) (<-chan external.Event, error) {
	if in.Instruction != "" && len(in.Messages) > 0 && in.Messages[len(in.Messages)-1].Text() == in.Instruction {
		in.Messages = in.Messages[:len(in.Messages)-1]
	}
	params := t.turnParams(inputs(in))
	// 0.180.0 does not accept user input and toolOutput together. Reattach
	// the reviewed receipt as a function output, never as a new user order.
	if in.ResultName != "" && t.wireName != nil && len(in.Messages) > 0 {
		m := in.Messages[0]
		if m.Role != "tool" || len(m.Parts) == 0 || m.Parts[0].ToolResult == nil {
			return nil, external.Other
		}
		body := []object{{"type": "input_text", "text": m.Text()}}
		for _, part := range m.Parts[0].ToolResult.Content {
			if img := part.Image; img != nil {
				body = append(body, object{"type": "input_image", "image_url": "data:" + img.MediaType + ";base64," + base64.StdEncoding.EncodeToString(img.Data)})
			}
		}
		params["input"] = []any{}
		name := in.ResultName
		if in.ResultVia != "" {
			name = in.ResultVia
		}
		params["toolOutput"] = object{"kind": "toolResult", "namespace": "mcp__sprout", "name": t.wireName(name), "output": body, "retain": true}
	}
	if in.Instruction != "" {
		params["additionalContext"] = object{"instructions": object{"kind": "application", "value": in.Instruction}}
	}
	if len(in.Schema) > 0 {
		params["outputSchema"] = in.Schema
	}
	if t.effort != "" {
		params["effort"] = t.effort
	}
	var r struct{ Turn struct{ ID string } }
	if err := t.call(ctx, "turn/start", params, &r); err != nil {
		return nil, err
	}
	if r.Turn.ID == "" {
		return nil, external.Other
	}
	t.mu.Lock()
	t.active = r.Turn.ID
	t.mu.Unlock()
	out := make(chan external.Event, 16)
	go t.events(ctx, r.Turn.ID, out)
	return out, nil
}
func (t *thread) Steer(ctx context.Context, in external.Input) error {
	t.mu.Lock()
	id := t.active
	t.mu.Unlock()
	if id == "" {
		return external.ErrSteerUnsupported
	}
	return t.call(ctx, "turn/steer", object{"threadId": t.id, "expectedTurnId": id, "input": inputs(in)}, nil)
}
func (t *thread) Cancel(ctx context.Context) error {
	t.mu.Lock()
	id := t.active
	t.mu.Unlock()
	if id == "" {
		return nil
	}
	return t.call(ctx, "turn/interrupt", object{"threadId": t.id, "turnId": id}, nil)
}

func (t *thread) Answer(ctx context.Context, id string, d external.Decision) error {
	t.mu.Lock()
	method := t.requests[id]
	delete(t.requests, id)
	t.mu.Unlock()
	reply := object{"id": json.RawMessage(id)}
	switch method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
		decision := "decline"
		if d == external.AllowOnce {
			decision = "accept"
		}
		reply["result"] = object{"decision": decision}
	case "item/permissions/requestApproval":
		reply["result"] = object{"permissions": object{}, "scope": "turn"}
	case "mcpServer/elicitation/request":
		reply["result"] = object{"action": "decline", "content": nil, "_meta": nil}
	case "execCommandApproval", "applyPatchApproval":
		reply["result"] = object{"decision": "abort"}
	case "":
		return external.Other
	default:
		reply["error"] = object{"code": -32601, "message": "Unsupported request"}
	}
	return t.Send(ctx, reply)
}

type tokens struct{ InputTokens, CachedInputTokens, OutputTokens, ReasoningOutputTokens int }
type turnError struct {
	CodexErrorInfo json.RawMessage
	ResetsAt       int64
}

func (e turnError) kind() external.Failure {
	var k string
	if json.Unmarshal(e.CodexErrorInfo, &k) != nil {
		var reasons map[string]struct{ HTTPStatusCode int }
		_ = json.Unmarshal(e.CodexErrorInfo, &reasons)
		for reason, info := range reasons {
			if info.HTTPStatusCode == 401 {
				return external.NotLoggedIn
			}
			switch reason {
			case "httpConnectionFailed", "responseStreamConnectionFailed", "responseStreamDisconnected", "responseTooManyFailedAttempts":
				return external.Interrupted
			}
		}
	}
	switch k {
	case "usageLimitExceeded", "apiKeySpendLimitExceeded", "projectSpendLimitExceeded", "organizationSpendLimitExceeded", "gatewaySpendLimitExceeded":
		return external.Quota
	case "unauthorized":
		return external.NotLoggedIn
	case "contextWindowExceeded":
		return external.ContextLimit
	case "rateLimitExceeded", "flexUnavailable", "serverOverloaded", "internalServerError":
		return external.Interrupted
	}
	return external.Other
}

func (t *thread) events(ctx context.Context, turn string, out chan<- external.Event) {
	defer close(out)
	seen := map[string]bool{}
	for {
		select {
		case <-t.Done:
			return
		case <-ctx.Done():
			return
		case f := <-t.incoming:
			e := t.translate(f, turn, seen)
			if e.Kind == "" {
				continue
			}
			done := e.Kind == external.TurnDone || e.Kind == external.TurnFailed
			if done {
				t.mu.Lock()
				t.active = ""
				t.mu.Unlock()
			}
			select {
			case out <- e:
			case <-ctx.Done():
				return
			case <-t.Done:
				return
			}
			if done {
				return
			}
		}
	}
}

func (t *thread) translate(f frame, turn string, seen map[string]bool) (e external.Event) {
	if len(f.ID) > 0 {
		id := string(f.ID)
		t.mu.Lock()
		t.requests[id] = f.Method
		t.mu.Unlock()
		return external.Event{Kind: external.Permission, RequestID: id, Operation: external.Operation{Name: f.Method, Arguments: f.Params}}
	}
	var v struct {
		ThreadID, TurnID, Delta, ItemID string
		Item                            struct {
			Type, Text, ID   string
			Summary, Content json.RawMessage
		}
		TokenUsage struct{ Total tokens }
		Turn       struct {
			ID, Status string
			Error      turnError
		}
		Error      turnError
		WillRetry  bool
		RateLimits external.RateLimits
	}
	if json.Unmarshal(f.Params, &v) != nil {
		return external.Event{Kind: external.TurnFailed, Failure: external.Other}
	}
	if v.ThreadID != "" && v.ThreadID != t.id || v.TurnID != "" && v.TurnID != turn {
		return e
	}
	switch f.Method {
	case "item/agentMessage/delta":
		if !seen[v.ItemID] {
			e.Kind = external.TextDelta
			e.Text = v.Delta
		}
	case "item/completed", "item/started":
		switch v.Item.Type {
		case "contextCompaction":
			if f.Method == "item/completed" && !seen[v.Item.ID] {
				seen[v.Item.ID] = true
				e.Kind = external.Compacted
			}
		case "reasoning":
			if f.Method == "item/completed" && !seen[v.Item.ID] {
				seen[v.Item.ID] = true
				var summary, content []string
				if len(v.Item.Summary) > 0 && json.Unmarshal(v.Item.Summary, &summary) != nil || len(v.Item.Content) > 0 && json.Unmarshal(v.Item.Content, &content) != nil {
					return external.Event{Kind: external.TurnFailed, Failure: external.Other}
				}
				if text := strings.Join(append(summary, content...), "\n"); text != "" {
					e.Kind, e.Text = external.ReasoningDone, text
				}
			}
		case "agentMessage":
			if f.Method == "item/completed" && !seen[v.Item.ID] {
				seen[v.Item.ID] = true
				e.Kind = external.MessageDone
				e.Text = v.Item.Text
			}
		case "commandExecution", "fileChange", "webSearch", "imageGeneration", "collabAgentToolCall":
			e.Kind = external.ToolStarted
			if f.Method == "item/completed" {
				e.Kind = external.ToolFinished
			}
			e.Operation.Name = v.Item.Type
			e.RequestID = v.Item.ID
		}
	case "thread/tokenUsage/updated":
		next := v.TokenUsage.Total
		if next == t.usage || next.InputTokens < t.usage.InputTokens || next.OutputTokens < t.usage.OutputTokens {
			return e
		}
		e.Kind = external.Usage
		e.Usage.InputTokens = next.InputTokens - t.usage.InputTokens
		e.Usage.CachedInputTokens = max(0, next.CachedInputTokens-t.usage.CachedInputTokens)
		e.Usage.OutputTokens = next.OutputTokens - t.usage.OutputTokens
		e.Usage.ReasoningTokens = max(0, next.ReasoningOutputTokens-t.usage.ReasoningOutputTokens)
		t.usage = next
	case "account/rateLimits/updated":
		for _, w := range []*external.Window{v.RateLimits.Primary, v.RateLimits.Secondary} {
			if w != nil && w.UsedPercent >= 100 && w.ResetsAt > time.Now().Unix() {
				t.reset = max(w.ResetsAt, t.reset)
			}
		}
	case "error":
		if !v.WillRetry && v.TurnID == turn {
			e.Kind = external.TurnFailed
			e.Failure = v.Error.kind()
			e.ResetsAt = max(t.reset, v.Error.ResetsAt)
		}
	case "turn/completed":
		if v.Turn.ID != turn {
			return e
		}
		e.Kind = external.TurnFailed
		e.Failure = v.Turn.Error.kind()
		e.ResetsAt = max(t.reset, v.Turn.Error.ResetsAt)
		switch v.Turn.Status {
		case "completed":
			e.Kind = external.TurnDone
		case "interrupted":
			e.Failure = external.Interrupted
		}
	}
	return e
}
