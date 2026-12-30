package assistant

import (
	"context"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// Observation calls return a proposal to the owning workflow. They have no
// permission to execute a proposed tool, even when its schema was advertised.
func (r *Runtime) observe(ctx context.Context, name string, q observation.Task) (llm.Response, error) {
	a := r.definition(ctx, workdata.Work{Submission: workdata.Submission{Model: q.Model}})
	if r.definitions != nil {
		d, ok := r.captured(ctx)[name]
		if !ok {
			return llm.Response{}, recorderr.ErrNotFound
		}
		a = d.Agent
	}
	a.ID = name
	// The owning workflows label individual research phases and memory passes.
	if name != "memory" && name != "proactivity" && name != "ideas" || llm.Category(ctx) == "unclassified" {
		ctx = llm.WithCategory(ctx, name)
	}
	return runObservation(ctx, r.entry, a, q)
}

// VisualObservation inherits the invoking definition and its reviews. A
// screenshot can never trigger a tool on behalf of the caller.
func VisualObservation(entry agent.Entry) func(context.Context, observation.Task) (llm.Response, error) {
	return func(ctx context.Context, q observation.Task) (llm.Response, error) {
		d, ok := ctx.Value(boundAgent{}).(Definition)
		if !ok {
			return llm.Response{}, recorderr.ErrNotFound
		}
		a := d.Agent
		q.Proposals = nil
		return runObservation(ctx, entry, a, q)
	}
}

func runObservation(ctx context.Context, entry agent.Entry, a agent.Agent, q observation.Task) (llm.Response, error) {
	a, in := observation.Blueprint(a, q)
	result, err := entry(ctx, &a, in, nil)
	if err != nil {
		return llm.Response{}, err
	}
	return llm.Response{Message: result.Final[0].Message, Usage: result.Usage}, nil
}

// ImageObservation deliberately excludes chat prompts, conversation history
// and tools. Keep the pinned role's model and input/output reviews.
func ImageObservation(entry agent.Entry, acceptsImages func(string) bool, category string) func(context.Context, bool, observation.Task) (string, error) {
	return func(ctx context.Context, inspection bool, q observation.Task) (string, error) {
		defs, _ := ctx.Value(definitionsKey{}).(Registry)
		a := defs["chat"].Agent
		for _, item := range q.Input {
			if len(item.Images) == 0 || (a.Model.Ref != "" && (a.Model.Runtime != "" && a.Model.ImageInput || a.Model.Runtime == "" && acceptsImages(a.Model.Ref))) {
				continue
			}
			if !inspection {
				return "", &llm.CapabilityError{Capability: "image input"}
			}
			a = defs["browser"].Agent
			if a.Model.Ref == "" || (!a.Model.ImageInput && (a.Model.Runtime != "" || !acceptsImages(a.Model.Ref))) {
				return "", &llm.CapabilityError{Capability: "image input"}
			}
		}
		if a.Model.Ref == "" {
			return "", &llm.RouteError{Reason: "main model unavailable"}
		}
		a.Prompts = nil
		q.Proposals = nil
		q.ProviderRetries = 0
		reply, err := runObservation(llm.WithCategory(ctx, category), entry, a, q)
		if err != nil {
			return "", err
		}
		if len(reply.Message.Calls()) != 0 {
			return "", llm.ErrEmptyReply
		}
		return reply.Message.Text(), nil
	}
}

// Capture the current published definitions once per independent worker pass.
func (r *Runtime) ImageObservationContext(ctx context.Context) (context.Context, error) {
	ctx, err := r.restore(ctx, r.currentPromptSnapshot(ctx))
	if err != nil {
		return ctx, err
	}
	return r.bindAgent(ctx, workdata.Work{Submission: workdata.Submission{Kind: workdata.KindChat}}), nil
}

// ObserveCurrent captures the role definitions and prompt snapshot of a
// standalone observation before the domain constructs its model input.
func (r *Runtime) ObserveCurrent(ctx context.Context, role string, build func(context.Context) observation.Task) (llm.Response, error) {
	ctx = r.currentPromptContext(ctx)
	ctx = context.WithValue(ctx, definitionsKey{}, r.definitions())
	return r.observe(ctx, role, build(ctx))
}
