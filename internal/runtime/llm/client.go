package llm

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

type route struct {
	provider Provider
	spec     ModelSpec
}
type Client struct {
	mu        sync.RWMutex
	observe   Observer
	routes    map[string]route
	providers map[string]bool
}

func clone(s ModelSpec) ModelSpec {
	s.Inputs = slices.Clone(s.Inputs)
	s.Thinking = slices.Clone(s.Thinking)
	return s
}
func NewClient(providers map[string]ProviderRegistration) (*Client, error) {
	c := &Client{routes: map[string]route{}, providers: map[string]bool{}}
	for id, r := range providers {
		if id == "" || strings.ContainsAny(id, "/ \t\n") || r.Provider == nil || len(r.Models) == 0 {
			return nil, errors.New("invalid provider registration")
		}
		c.providers[id] = true
		for _, m := range r.Models {
			ref := id + "/" + m.Name
			if m.Name == "" || strings.TrimSpace(m.Name) != m.Name || m.ContextWindow < 0 || m.MaxOutputTokens < 0 || c.routes[ref].provider != nil {
				return nil, errors.New("invalid model registration")
			}
			if len(m.Inputs) == 0 {
				m.Inputs = []Modality{"text"}
			}
			if len(m.Thinking) == 0 {
				m.Thinking = []ThinkingMode{"default"}
			}
			for _, v := range m.Inputs {
				if v != "text" && v != "image" {
					return nil, errors.New("invalid input modality")
				}
			}
			for _, v := range m.Thinking {
				if v == "" || !v.Valid() {
					return nil, errors.New("invalid thinking mode")
				}
			}
			if r.DefaultThinkingOnly {
				m.Thinking = []ThinkingMode{ThinkingDefault}
			}
			c.routes[ref] = route{r.Provider, clone(m)}
		}
	}
	return c, nil
}

// Install publishes validated routes without evicting references pinned
// by earlier runs. No network call is made while the table is locked.
func (c *Client) Install(next *Client, retired ...string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.routes = maps.Clone(c.routes)
	c.providers = maps.Clone(c.providers)
	// A replacement or deletion must not leave an old credential reachable
	// from an unpinned call. A role-only change retains the previous model IDs.
	if len(retired) > 0 {
		maps.DeleteFunc(c.routes, func(ref string, _ route) bool {
			id, _, _ := strings.Cut(ref, "/")
			return slices.Contains(retired, id)
		})
		for _, id := range retired {
			delete(c.providers, id)
		}
	}
	maps.Copy(c.routes, next.routes)
	maps.Copy(c.providers, next.providers)
}

// SetObserver binds accounting independently from the installed routes.
func (c *Client) SetObserver(observer Observer) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.observe = observer
}

type routeKey struct{ client *Client }
type pinnedRoutes struct {
	routes    map[string]route
	providers map[string]bool
}

// Pin keeps subsequent calls in the same execution on one immutable table.
func (c *Client) Pin(ctx context.Context) context.Context {
	key := routeKey{c}
	if ctx.Value(key) != nil {
		return ctx
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return context.WithValue(ctx, key, pinnedRoutes{c.routes, c.providers})
}

func (c *Client) Model(ref string) (ModelSpec, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	r, ok := c.routes[ref]
	return clone(r.spec), ok
}
func (c *Client) Complete(ctx context.Context, q Request, sink StreamSink) (Response, error) {
	return c.complete(ctx, q, sink, nil)
}

// CompleteObserved starts provider telemetry after resolving the pinned route.
// A directly supplied provider receives the original request without routing.
func CompleteObserved(ctx context.Context, p Provider, q Request, sink StreamSink, start func(context.Context) (context.Context, func())) (Response, error) {
	if c, ok := p.(*Client); ok {
		return c.complete(ctx, q, sink, start)
	}
	ctx, stop := start(ctx)
	defer stop()
	return p.Complete(ctx, q, sink)
}

func (c *Client) complete(ctx context.Context, q Request, sink StreamSink, startProvider func(context.Context) (context.Context, func())) (result Response, failure error) {
	var zero Response
	id, name, ok := strings.Cut(q.Model, "/")
	if !ok || id == "" || name == "" {
		return zero, &RouteError{q.Model, "malformed"}
	}
	c.mu.RLock()
	table, pinned := ctx.Value(routeKey{c}).(pinnedRoutes)
	if !pinned {
		table = pinnedRoutes{c.routes, c.providers}
	}
	observe := c.observe
	c.mu.RUnlock()
	known := table.providers[id]
	r, ok := table.routes[q.Model]
	if !known {
		return zero, &RouteError{q.Model, "unknown_provider"}
	}
	if !ok {
		return zero, &RouteError{q.Model, "unknown_model"}
	}
	if !q.Thinking.Valid() {
		return zero, &CapabilityError{q.Model, "thinking"}
	}
	if q.Thinking == "" {
		q.Thinking = ThinkingDefault
	}
	requested := q.Thinking
	if !slices.Contains(r.spec.Thinking, requested) {
		q.Thinking = ThinkingDefault
	}
	if q.MaxOutputTokens == 0 {
		q.MaxOutputTokens = r.spec.MaxOutputTokens
	}
	if q.MaxOutputTokens < 0 || r.spec.MaxOutputTokens > 0 && q.MaxOutputTokens > r.spec.MaxOutputTokens {
		return zero, &CapabilityError{q.Model, "max_output_tokens"}
	}
	for i, b := range q.CacheBreakpoints {
		if b < 0 || b >= len(q.Messages) || i > 0 && b <= q.CacheBreakpoints[i-1] {
			return zero, errors.New("invalid cache breakpoint")
		}
	}
	seen := map[string]bool{}
	for _, t := range q.Tools {
		if seen[t.Name] || t.Name == "" || !json.Valid(t.Parameters) {
			return zero, errors.New("invalid tool definition")
		}
		seen[t.Name] = true
	}
	switch q.ToolChoice.Mode {
	case "", "auto", "none":
	case "required":
		if len(q.Tools) == 0 {
			return zero, &CapabilityError{q.Model, "required"}
		}
	case "tool":
		if !r.spec.ForceTool || !seen[q.ToolChoice.Name] {
			return zero, &CapabilityError{q.Model, "force_tool"}
		}
	default:
		return zero, errors.New("invalid tool choice")
	}
	if q.ToolChoice.Mode != "tool" && q.ToolChoice.Name != "" {
		return zero, errors.New("unexpected tool name")
	}
	messages, err := prepare(q.Messages, id, name, slices.Contains(r.spec.Inputs, "image"))
	if err != nil {
		return zero, err
	}
	q.Messages = messages
	q.Model = name
	if err = ctx.Err(); err != nil {
		return zero, err
	}
	ctx = telemetry.With(ctx, "thinking_requested", requested, "thinking_effective", q.Thinking)
	if startProvider != nil {
		var stop func()
		ctx, stop = startProvider(ctx)
		defer stop()
	} else if requested != q.Thinking {
		telemetry.Logger(ctx).InfoContext(ctx, "provider using default thinking")
	}
	start := time.Now()
	res, err := r.provider.Complete(ctx, q, sink)
	defer func() {
		// Even a rejected reply can carry billable usage. Expose only those
		// counters on failure so the provider log and observer agree.
		result.Usage = res.Usage.Reported(failure)
		if observe != nil {
			observe(Call{Provider: id, Model: name, Category: Category(ctx), Usage: result.Usage, Failed: failure != nil, Duration: time.Since(start)})
		}
	}()
	if err != nil {
		return zero, err
	}
	if res.Model == "" {
		res.Model = name
	}
	actual := res.Model
	res.Model = id + "/" + actual
	if res.Message.Role != "assistant" {
		return zero, &ProtocolError{Kind: "malformed_response", CallIndex: -1, Usage: res.Usage}
	}
	calls := map[string]bool{}
	visible := false
	res.Message.Parts = slices.Clone(res.Message.Parts)
	for i, p := range res.Message.Parts {
		bad := func(kind ProtocolErrorKind) error {
			return &ProtocolError{Kind: kind, CallIndex: i, Usage: res.Usage, RequestID: res.RequestID, StopReason: res.StopReason}
		}
		if !validShape("assistant", p) {
			return zero, bad("malformed_response")
		}
		if p.Type == "reasoning" || p.Provider != nil || p.Signature != "" {
			meta := ProviderMeta{Provider: id, Model: actual}
			if p.Provider != nil {
				meta.Data = p.Provider.Data
			}
			res.Message.Parts[i].Provider = &meta
		}
		if p.Type == "text" && p.Text != "" {
			visible = true
		}
		if t := p.ToolCall; t != nil {
			if res.StopReason == "max_tokens" {
				return zero, bad("truncated_tool_call")
			}
			if t.ID == "" {
				return zero, bad("missing_call_id")
			}
			if calls[t.ID] {
				return zero, bad("duplicate_call_id")
			}
			if t.Name == "" {
				return zero, bad("missing_tool_name")
			}
			calls[t.ID] = true
		}
	}
	if len(calls) == 0 && !visible {
		if len(res.Message.Parts) > 0 {
			return zero, &ProtocolError{Kind: "thinking_only", CallIndex: -1, Usage: res.Usage}
		}
		return zero, ErrEmptyReply
	}
	if res.StopReason == "" {
		res.StopReason = "end_turn"
		if len(calls) > 0 {
			res.StopReason = "tool_use"
		}
	}
	return res, nil
}
func validShape(role Role, p Part) bool {
	if (p.Type == "image") != (p.Image != nil) || (p.Type == "tool_call") != (p.ToolCall != nil) || (p.Type == "tool_result") != (p.ToolResult != nil) {
		return false
	}
	if p.Type != "text" && p.Type != "reasoning" && p.Text != "" {
		return false
	}
	switch p.Type {
	case "text":
		return role == "user" || role == "assistant"
	case "image":
		return role == "user" && len(p.Image.Data) > 0
	case "tool_result":
		return role == "tool"
	case "reasoning", "tool_call":
		return role == "assistant"
	}
	return false
}
func prepare(ms []Message, id, name string, images bool) ([]Message, error) {
	var out []Message
	var pending []string
	invalid := errors.New("llm: invalid message sequence")
	for _, m := range ms {
		if len(m.Parts) == 0 || len(pending) > 0 && m.Role != "tool" {
			return nil, invalid
		}
		next := Message{Role: m.Role}
		for _, p := range m.Parts {
			if !validShape(m.Role, p) {
				return nil, invalid
			}
			if p.Provider == nil || p.Provider.Provider != id || p.Provider.Model != name {
				if p.Type == "reasoning" {
					continue
				}
				p.Signature = ""
				p.Provider = nil
			}
			if t := p.ToolCall; t != nil {
				if t.ID == "" || t.Name == "" || slices.Contains(pending, t.ID) {
					return nil, invalid
				}
				pending = append(pending, t.ID)
			}
			if t := p.ToolResult; t != nil {
				if len(pending) == 0 || pending[0] != t.CallID {
					return nil, invalid
				}
				pending = pending[1:]
				for _, c := range t.Content {
					if !validShape("user", c) || c.Signature != "" || c.Provider != nil {
						return nil, invalid
					}
					if c.Image != nil && !images {
						return nil, &CapabilityError{id + "/" + name, "image_input"}
					}
				}
			}
			if p.Image != nil && !images {
				return nil, &CapabilityError{id + "/" + name, "image_input"}
			}
			next.Parts = append(next.Parts, p)
		}
		if len(next.Parts) > 0 {
			out = append(out, next)
		}
	}
	if len(pending) > 0 {
		return nil, invalid
	}
	return out, nil
}
