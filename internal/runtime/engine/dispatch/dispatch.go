// Package dispatch selects a registered engine for each role.
package dispatch

import (
	"context"
	"fmt"
	"maps"

	"github.com/dearsprout/sprout/internal/runtime/agent"
)

// RuntimeReader distinguishes a missing cursor from a built-in cursor with no name.
type RuntimeReader interface {
	RunRuntime(context.Context, string) (name string, found bool, err error)
}

// Entry binds the engine registry at assembly time. The caller defines the
// mapping from opaque agent IDs to engine names.
func Entry(engines map[string]agent.Engine, selectEngine func(role string) string, runs RuntimeReader) agent.Entry {
	registered := maps.Clone(engines)
	return func(ctx context.Context, a *agent.Agent, in agent.RunInput, sink agent.EventSink) (agent.RunResult, error) {
		var role string
		if a != nil {
			role = a.ID
		}
		reader := runs
		if in.Volatile {
			reader = nil
			if local := agent.MemoryLogFrom(ctx); local != nil {
				reader = local
			}
		}
		var name string
		var found bool
		if reader != nil && in.RunID != "" {
			var err error
			name, found, err = reader.RunRuntime(ctx, in.RunID)
			if err != nil {
				return agent.RunResult{}, &agent.PersistenceError{Cause: err}
			}
		}
		if !found {
			if a != nil {
				name = a.Model.Runtime
			}
			if name == "" {
				name = selectEngine(role)
			}
		} else if name == "" {
			name = "builtin"
		}
		if a != nil && a.Model.Runtime != "" {
			// A role-pinned model takes precedence over per-call advice.
			in.Model, in.Thinking = "", ""
		}
		engine := registered[name]
		if engine == nil {
			return agent.RunResult{}, fmt.Errorf("runtime %q is not registered for role %q", name, role)
		}
		return engine.Run(ctx, a, in, sink)
	}
}
