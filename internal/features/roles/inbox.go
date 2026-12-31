package roles

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	process "github.com/dearsprout/sprout/internal/capabilities/sandbox/process"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	skillcontext "github.com/dearsprout/sprout/internal/features/skills"
	"github.com/dearsprout/sprout/internal/features/stickers"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	rendered "github.com/dearsprout/sprout/internal/runtime/prompt"
)

type workInbox struct{ *services }

type processInbox struct{ *services }

type processStore interface {
	ProcessResults(context.Context, workdata.Work, int64) ([]process.Result, error)
	ParkProcesses(context.Context, workdata.Work, agent.Checkpoint) (bool, error)
}

func (r *services) Mailboxes() {
	r.Agent.Sources = []agent.Inbox{workInbox{r}, processInbox{r}}
	r.OnStop(func(ctx context.Context, e hook.Payload) (hook.Decision, error) {
		if err := r.Skills.CheckUses(ctx, skillcontext.SkillUses(agent.Current(ctx).Items)); err != nil {
			return hook.Decision{}, err
		}
		store, ok := r.Store.(processStore)
		if !ok {
			return hook.Decision{}, nil
		}
		parked, err := store.ParkProcesses(ctx, r.Work, agent.Current(ctx).Cursor)
		if parked {
			return hook.Decision{Verdict: hook.Wait, Reason: "input", Ref: r.Work.ID}, nil
		}
		if errors.Is(err, workdata.ErrWorkInputPending) || errors.Is(err, workdata.ErrProcessResultPending) {
			return hook.Decision{}, agent.ErrInput
		}
		return hook.Decision{}, err
	})
}

func (r workInbox) WaitForInput(ctx context.Context, after int64) bool {
	store, ok := r.Store.(interface {
		WaitWorkInput(context.Context, string, int64) bool
	})
	return ok && r.Work.InteractiveChat() && store.WaitWorkInput(ctx, r.Work.ID, after)
}

func (r workInbox) Since(ctx context.Context, id string, after int64) ([]agent.Item, int64, error) {
	store, ok := r.Store.(interface {
		WorkInputs(context.Context, workdata.Work, int64) ([]workdata.WorkInput, error)
	})
	if !ok || r.Work.Scheduled {
		return nil, after, nil
	}
	inputs, err := store.WorkInputs(ctx, r.Work, after)
	if err != nil || len(inputs) == 0 {
		return nil, after, err
	}
	cp := agent.Current(ctx).Cursor
	if r.Work.Kind == workdata.KindChat && (cp.Completed || cp.Inference.Active || len(cp.Pending) > 0) {
		if err := r.Store.ResetModelOutput(ctx, r.Work); err != nil {
			return nil, after, err
		}
	}
	var ids []string
	var accepted time.Time
	for _, i := range inputs {
		if i.Sticker != nil {
			ids = append(ids, i.Sticker.ID)
			accepted = i.AcceptedAt
		}
	}
	if len(ids) > 0 {
		if err := stickers.WaitForDescriptions(ctx, r.Store, ids, accepted); err != nil {
			return nil, after, err
		}
		// Read back only this batch. Anything admitted during the wait gets
		// its own deadline and must not advance the cursor prematurely.
		last := inputs[len(inputs)-1].Sequence
		inputs, err = store.WorkInputs(ctx, r.Work, after)
		if err != nil {
			return nil, after, err
		}
		for len(inputs) > 0 && inputs[len(inputs)-1].Sequence > last {
			inputs = inputs[:len(inputs)-1]
		}
	}
	var items []agent.Item
	for _, i := range inputs {
		item := agent.Text("user", i.Text).WithSourceURLs(i.SourceURLs)
		if i.Sticker != nil {
			item.QuotedData = []string{i.Sticker.Quoted()}
			item.AttachmentRefs = i.Sticker.WithPreview(nil)
		}
		items = append(items, item)
		after = i.Sequence
	}
	return items, after, nil
}

func (r processInbox) Since(ctx context.Context, id string, after int64) ([]agent.Item, int64, error) {
	store, ok := r.Store.(processStore)
	if !ok {
		return nil, after, nil
	}
	results, err := store.ProcessResults(ctx, r.Work, after)
	if err != nil || len(results) == 0 {
		return nil, after, err
	}
	cp := agent.Current(ctx).Cursor
	if r.Work.Kind == workdata.KindChat && (cp.Completed || cp.Inference.Active || len(cp.Pending) > 0) {
		if err := r.Store.ResetModelOutput(ctx, r.Work); err != nil {
			return nil, after, err
		}
	}
	var items []agent.Item
	for _, result := range results {
		wire, err := json.Marshal(map[string]any{"kind": "runtime.background_exec", "call_id": result.CallID, "round": result.Round, "result": result.Result})
		if err != nil {
			return nil, after, err
		}
		it := agent.Text("system", promptdata.Resolve(ctx, "process/wire")+"\n"+string(wire)).WithQuoted(true)
		it.Retain = true
		keys := []string{"process/completed"}
		if r.Work.Kind == workdata.KindChat {
			keys = append(keys, "process/public-reply")
		}
		if result.Result.FailureKind == "outcome_unknown" {
			keys = append(keys, "process/recovery-heading", "process/recovery")
		}
		for _, key := range keys {
			it.Guidance = append(it.Guidance, rendered.Block{ID: key, Body: promptdata.Resolve(ctx, key)})
		}
		items = append(items, it)
		after = result.Sequence
	}
	return items, after, nil
}
