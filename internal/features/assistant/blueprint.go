package assistant

import prompt "github.com/dearsprout/sprout/internal/features/prompts"

import (
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"context"
	"embed"
	"encoding/json"
	"errors"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/tool"

	"slices"
	"time"
)

//go:embed agents/*.md
var BuiltinAgents embed.FS

type Definition struct {
	FeedPlanningModel agent.Model
	ImageModel        agent.Model
	VideoModel        string
	Agent             agent.Agent

	Skills            []string
	RequiredToolFlags map[string]string
}
type Registry map[string]Definition

func (r *Runtime) SetAgents(load func() Registry) { r.definitions = load }

type boundAgent struct{}

func (r *Runtime) bindAgent(ctx context.Context, w workdata.Work) context.Context {
	if r.definitions == nil {
		return ctx
	}
	d, ok := r.captured(ctx)[r.roleKey(w)]
	if !ok {
		return ctx
	}
	return context.WithValue(ctx, boundAgent{}, d)
}
func allowed(names []string, name string) bool {
	return slices.ContainsFunc(names, func(v string) bool { return v == "*" || hook.Match(v, name) })
}
func (d Definition) permits(call tool.Call) bool {
	if !allowed(d.Agent.Tools, call.Name) {
		return false
	}
	if flag := d.RequiredToolFlags[call.Name]; flag != "" {
		var args map[string]json.RawMessage
		if json.Unmarshal([]byte(call.Arguments), &args) != nil || string(args[flag]) != "true" {
			return false
		}
	}
	if call.Name == "skill.open" || call.Name == "skill.read" {
		var arg struct{ ID string }
		return json.Unmarshal([]byte(call.Arguments), &arg) == nil && allowed(d.Skills, arg.ID)
	}
	return true
}
func (r *Runtime) allowedCall(ctx context.Context, w workdata.Work, c tool.Call) bool {
	d, ok := ctx.Value(boundAgent{}).(Definition)
	if !ok {
		return true
	}
	if !d.permits(c) {
		return false
	}
	current, exists := r.definitions()[r.roleKey(w)]
	if !exists || !current.permits(c) {
		return false
	}
	return true
}

func BoundMedia(ctx context.Context) (agent.Model, string) {
	d, _ := ctx.Value(boundAgent{}).(Definition)
	return d.ImageModel, d.VideoModel
}
func BoundModel(ctx context.Context) (agent.Model, bool) {
	d, ok := ctx.Value(boundAgent{}).(Definition)
	return d.Agent.Model, ok
}
func (r *Runtime) named(name string) agent.Agent {
	if r.definitions == nil {
		return agent.Agent{}
	}
	return r.definitions()[name].Agent
}
func (r *Runtime) summaryModel(ctx context.Context, selectModel func(context.Context, string) (string, error)) (string, error) {
	if m := r.named("activity").Model.Ref; m != "" {
		return m, nil
	}
	if selectModel == nil {
		return "", nil
	}
	return selectModel(ctx, "")
}
func (r *Runtime) summaryTimeout(limit time.Duration) time.Duration {
	if v := r.named("activity").Model.Timeout; v > 0 {
		return min(limit, v)
	}
	return limit
}

type definitionsKey struct{}

func (r *Runtime) SetDefinitionResolver(resolve func(context.Context, prompt.Snapshot) (context.Context, Registry, error)) {
	r.resolveDefinitions = resolve
}
func (r *Runtime) captured(ctx context.Context) Registry {
	if defs, ok := ctx.Value(definitionsKey{}).(Registry); ok {
		return defs
	}
	return r.definitions()
}
func (r *Runtime) restore(ctx context.Context, snapshot prompt.Snapshot) (context.Context, error) {
	if len(snapshot.Definitions()) > 0 {
		if r.resolveDefinitions == nil {
			return ctx, errors.New("definition resolver unavailable")
		}
		bound, defs, err := r.resolveDefinitions(ctx, snapshot)
		if err != nil {
			return ctx, err
		}
		ctx = context.WithValue(bound, definitionsKey{}, defs)
	}
	return prompt.WithSnapshot(ctx, snapshot), nil
}
