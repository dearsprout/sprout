package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

type workPromptStore interface {
	ExtendWorkPrompts(context.Context, workdata.Work, json.RawMessage, json.RawMessage) error
	PinWorkPrompts(context.Context, workdata.Work, json.RawMessage) (json.RawMessage, error)
	WorkPrompts(context.Context, string, string) (json.RawMessage, error)
}

// SetPromptCatalog binds an instance-local resolver before starting workers.
func (r *Runtime) SetPromptCatalog(c *prompt.Catalog) { r.prompts = c }

func (r *Runtime) currentPromptSnapshot(ctx context.Context) prompt.Snapshot {
	if r.prompts == nil {
		return prompt.Defaults()
	}
	snapshot, err := r.prompts.Reload()
	if err != nil {
		slog.WarnContext(ctx, "prompt bundle rejected; retaining last valid revision", "revision", snapshot.Revision(), telemetry.FailureAt("prompts.compile", err))
	}
	return snapshot
}
func (r *Runtime) currentPromptContext(ctx context.Context) context.Context {
	return prompt.WithSnapshot(ctx, r.currentPromptSnapshot(ctx))
}
func (r *Runtime) workPromptContext(ctx context.Context, work workdata.Work) (context.Context, error) {
	store := r.store
	// Read the saved revision before consulting any edited files. Recovery never
	// depends on the continued existence of the override directory.
	raw, err := store.WorkPrompts(ctx, work.SessionID, work.ID)
	if err != nil {
		return ctx, err
	}
	if len(raw) == 0 {
		if work.Resume != nil {
			return ctx, fmt.Errorf("%w: work checkpoint has no prompt snapshot", recorderr.ErrInvalid)
		}
		snapshot := r.currentPromptSnapshot(ctx)
		candidate, e := json.Marshal(snapshot)
		if e != nil {
			return ctx, e
		}
		raw, err = store.PinWorkPrompts(ctx, work, candidate)
		if err != nil {
			return ctx, err
		}
	}
	snapshot, extended, err := prompt.Recover(raw, func() prompt.Snapshot { return r.currentPromptSnapshot(ctx) })
	if err != nil {
		// A pinned revision cannot change between attempts. Allow the worker
		// to settle it at the failure limit instead of reacquiring it forever.
		return ctx, fmt.Errorf("%w: decode work prompt snapshot: %w", recorderr.ErrInvalid, err)
	}
	if extended {
		candidate, err := json.Marshal(snapshot)
		if err != nil {
			return ctx, err
		}
		if err := store.ExtendWorkPrompts(ctx, work, raw, candidate); err != nil {
			return ctx, err
		}
	}
	return r.restore(ctx, snapshot)
}
func (r *Runtime) savedPromptContext(ctx context.Context, work workdata.Work) (context.Context, error) {
	raw, err := r.store.WorkPrompts(ctx, work.SessionID, work.ID)
	if err != nil {
		return ctx, err
	}
	if len(raw) == 0 {
		return ctx, fmt.Errorf("%w: work has no prompt snapshot", recorderr.ErrInvalid)
	}
	snapshot, err := prompt.Decode(raw)
	if err != nil {
		return ctx, err
	}
	return r.restore(ctx, snapshot)
}
