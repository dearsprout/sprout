package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/agent/internal/stdio"
	"github.com/dearsprout/sprout/internal/runtime/engine/external"
)

type object = map[string]any
type frame struct {
	JSONRPC, Method    string
	ID, Params, Result json.RawMessage
	Error              *rpcError
}
type rpcError struct {
	Code int
	Data json.RawMessage
}

func (e rpcError) failure(method string) error {
	// ACP -32002 means resource not found. It is only conclusive on a
	// handle lookup. Never turn generic rate limits into account exhaustion.
	if e.Code == -32000 {
		return external.NotLoggedIn
	}
	var data struct {
		Code, Reason string
		ResetsAt     int64
	}
	_ = json.Unmarshal(e.Data, &data)
	if (method == "session/load" || method == "session/resume") && (e.Code == -32002 || data.Code == "SESSION_NOT_FOUND") {
		return external.ErrThreadMissing
	}
	transient := e.Code == -32800
	for _, reason := range []string{data.Code, data.Reason} {
		switch reason {
		case "UNAUTHENTICATED", "AUTH_REQUIRED":
			return external.NotLoggedIn
		case "QUOTA_EXHAUSTED", "USAGE_LIMIT_EXCEEDED":
			if data.ResetsAt > 0 {
				return &external.Limit{ResetsAt: time.Unix(data.ResetsAt, 0)}
			}
			return external.Quota
		case "CONTEXT_LENGTH_EXCEEDED", "CONTEXT_WINDOW_EXCEEDED":
			return external.ContextLimit
		case "CANCELLED", "CONNECTION_LOST", "UNAVAILABLE":
			transient = true
		case "DEADLINE_EXCEEDED", "TIMEOUT", "NETWORK_ERROR", "RATE_LIMITED", "RESOURCE_EXHAUSTED":
			if method != "session/prompt" {
				transient = true
			}
		}
	}
	if transient {
		return external.Interrupted
	}
	return external.Other
}

type capabilities struct {
	LoadSession         bool
	SessionCapabilities struct {
		Resume       *struct{}
		SystemPrompt *struct{ Mode struct{ Override *struct{} } }
	}
	PromptCapabilities struct{ Image bool }
	MCPCapabilities    struct{ HTTP bool }
}

type connection struct {
	*stdio.Process
	frames chan frame
	next   int
	caps   capabilities
}

// A single ordered reader keeps every update before its prompt reply and
// drains replay through the load reply. No concurrent calls, except notifications
// and permission responses, which require no response of their own.
func (c *connection) read() {
	defer close(c.frames)
	scanner := bufio.NewScanner(c.Output)
	scanner.Buffer(make([]byte, 64<<10), 32<<20)
	for scanner.Scan() {
		var f frame
		if json.Unmarshal(scanner.Bytes(), &f) != nil || f.JSONRPC != "2.0" {
			return
		}
		select {
		case c.frames <- f:
		case <-c.Done:
			return
		}
	}
}

func (c *connection) request(ctx context.Context, method string, params object) (string, error) {
	c.next++
	return strconv.Itoa(c.next), c.Send(ctx, object{"jsonrpc": "2.0", "id": c.next, "method": method, "params": params})
}

func (c *connection) receive(ctx context.Context, method, id string, dest any, notify func(frame) error) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case f, ok := <-c.frames:
			if !ok {
				return external.Interrupted
			}
			if f.Method != "" {
				if notify != nil && (f.Method == "session/update" && len(f.ID) == 0 || f.Method == "session/request_permission" && len(f.ID) != 0) {
					if err := notify(f); err != nil {
						return err
					}
				} else if len(f.ID) != 0 {
					// No filesystem, terminal, authentication or unnegotiated client RPCs.
					resp := object{"jsonrpc": "2.0", "id": f.ID, "error": object{"code": -32601, "message": "Method not found"}}
					if err := c.Send(ctx, resp); err != nil {
						return err
					}
				}
				continue
			}
			if string(f.ID) != id {
				continue
			}
			if f.Error != nil {
				return f.Error.failure(method)
			}
			if len(f.Result) == 0 || f.Result[0] != '{' || dest != nil && json.Unmarshal(f.Result, dest) != nil {
				return external.Other
			}
			return nil
		}
	}
}

func (c *connection) call(ctx context.Context, method string, params object, dest any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	id, err := c.request(ctx, method, params)
	if err != nil {
		return err
	}
	return c.receive(ctx, method, id, dest, nil)
}

func (c *connection) initialize(ctx context.Context) (string, error) {
	var v struct {
		ProtocolVersion   int
		AgentInfo         struct{ Version string }
		AgentCapabilities capabilities
	}
	if err := c.call(ctx, "initialize", object{"protocolVersion": 1, "clientInfo": object{"name": "sprout", "version": "1"}, "clientCapabilities": object{}}, &v); err != nil {
		return "", err
	}
	if v.ProtocolVersion != 1 {
		return "", external.Other
	}
	c.caps = v.AgentCapabilities
	return v.AgentInfo.Version, nil
}

func failed(err error) external.Event {
	event := external.Event{Kind: external.TurnFailed, Failure: external.Other}
	var limit *external.Limit
	if errors.As(err, &limit) {
		event.ResetsAt = limit.ResetsAt.Unix()
	}
	var failure external.Failure
	if errors.As(err, &failure) {
		event.Failure = failure
	}
	return event
}
