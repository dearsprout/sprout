package skill

import recorderr "github.com/dearsprout/sprout/internal/shared/record"

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"slices"
	"strings"
)

type StateReader interface {
	Enabled(context.Context, string, agent.Scope) (string, bool, error)
}

func (c *Catalog) Enabled(ctx context.Context, id string, _ agent.Scope) (string, bool, error) {
	item, err := c.Open(ctx, id)
	if errors.Is(err, recorderr.ErrNotFound) || errors.Is(err, ErrUnavailable) {
		return "", false, nil
	}
	return item.Version, err == nil, err
}

type Kit struct {
	items []Skill
	state StateReader
}

func NewKit(items []Skill, state StateReader) *Kit { return &Kit{slices.Clone(items), state} }
func (k *Kit) ToolNames() []string                 { return []string{"skill.open", "skill.read"} }
func (k *Kit) allowed(ctx context.Context, item Skill, scope agent.Scope) (bool, error) {
	if k.state == nil {
		return false, ErrUnavailable
	}
	version, ok, err := k.state.Enabled(ctx, item.ID, scope)
	return ok && version == item.Version, err
}
func (k *Kit) Listing(ctx context.Context, in prompt.RenderInput) (string, error) {
	var visible []Skill
	for _, item := range k.items {
		if item.excludeFromPrompt {
			continue
		}
		ok, err := k.allowed(ctx, item, agent.Scope{Principal: in.Principal, Origin: in.Origin})
		if err != nil {
			return "", err
		}
		if ok {
			visible = append(visible, item)
		}
	}
	return Listing(visible)(ctx, in)
}

// Listing takes a set from a single policy read, so checking previous uses
// and forming the new manifest cannot straddle a grant change.
func Listing(visible []Skill) prompt.Dynamic {
	return func(context.Context, prompt.RenderInput) (string, error) {
		var b strings.Builder
		for _, item := range visible {
			row, err := json.Marshal(item)
			if err != nil {
				return "", err
			}
			if b.Len()+len(row)+1 > 8192 {
				break
			}
			b.WriteByte('\n')
			b.Write(row)
		}
		return b.String(), nil
	}
}
func Receipt(s Skill, path string) (any, error) {
	if path != "" {
		body, err := s.ReadResource(path)
		if err != nil {
			return nil, err
		}
		return map[string]string{"id": s.ID, "version": s.Version, "path": path, "body": body}, nil
	}
	paths, err := s.ResourcePaths()
	if err != nil {
		return nil, err
	}
	result := map[string]any{"id": s.ID, "name": s.Name, "version": s.Version, "body": s.Body, "resources": paths}
	if s.Amends != "" {
		result["amends"] = s.Amends
	}
	return result, nil
}
func (k *Kit) Register(reg *tool.Registry, describe func(string) string) error {
	for _, name := range k.ToolNames() {
		schema := `{"type":"object","additionalProperties":false,"properties":{"id":{"type":"string"}},"required":["id"]}`
		if name == "skill.read" {
			schema = `{"type":"object","additionalProperties":false,"properties":{"id":{"type":"string"},"path":{"type":"string"}},"required":["id","path"]}`
		}
		err := reg.Register(tool.Definition{Tool: llm.Tool{Name: name, Description: describe(name), Parameters: json.RawMessage(schema)}, Version: "1", Annotations: tool.Annotations{ReadOnly: true}, Handler: func(ctx context.Context, a tool.Action) (tool.Result, error) {
			var q struct{ ID, Path string }
			if json.Unmarshal([]byte(a.Arguments), &q) != nil || q.ID == "" || (q.Path != "") != (name == "skill.read") {
				return tool.Result{IsError: true, Text: "invalid arguments"}, nil
			}
			for _, s := range k.items {
				if s.ID != q.ID {
					continue
				}
				ok, err := k.allowed(ctx, s, a.Scope)
				if err != nil {
					return tool.Result{}, err
				}
				if !ok {
					break
				}
				result, err := Receipt(s, q.Path)
				if err != nil {
					return tool.Result{}, err
				}
				data, err := json.Marshal(result)
				if err != nil {
					return tool.Result{}, err
				}
				if ok, err = k.allowed(ctx, s, a.Scope); err != nil || !ok {
					return tool.Result{}, errors.Join(ErrUnavailable, err)
				}
				return tool.Result{Text: string(data), Retain: name == "skill.open"}, nil
			}
			return tool.Result{Text: fmt.Sprint(ErrUnavailable), IsError: true}, nil
		}})
		if err != nil {
			return err
		}
	}
	return nil
}
