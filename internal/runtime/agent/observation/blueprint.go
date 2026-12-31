// Package observation declares single-step, non-dispatching roles.
package observation

import (
	"slices"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	retry "github.com/dearsprout/sprout/internal/runtime/agent/retry"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type Task struct {
	Thinking        llm.ThinkingMode
	Model           string
	Prompt          string
	Input           []agent.Item
	Proposals       []llm.Tool
	Timeout         time.Duration
	ProviderRetries int
}

// Proposals describe a possible answer. They never grant execution rights.
func Blueprint(a agent.Agent, t Task) (agent.Agent, agent.RunInput) {
	a.Dynamic = nil
	// Dispatch clears per-run overrides on pinned roles. Apply the observation
	// policy to this private agent copy without changing the parent model.
	if a.Model.Runtime == "builtin" && t.Thinking == llm.ThinkingDisabled {
		a.Model.Thinking = t.Thinking
	}
	a.Budget = agent.Budget{MaxSteps: 1, MaxAttempts: 1}
	if t.Timeout > 0 {
		a.Model.Timeout = t.Timeout
	}
	if t.ProviderRetries > 0 {
		a.Budget.MaxAttempts += t.ProviderRetries
		a.Budget.Retries = retry.RetryPolicy{retry.RetryProvider: t.ProviderRetries}
	}
	a.Prompts = append(slices.Clone(a.Prompts), prompt.Block{Body: t.Prompt})
	a.Tools = nil
	a.Registry = nil
	a.Output = &agent.OutputSpec{Proposal: append([]llm.Tool{}, t.Proposals...)}
	if len(t.Proposals) == 0 {
		a.Choice = llm.ToolChoice{Mode: "none"}
	}
	return a, agent.RunInput{RunID: record.NewID(), Volatile: true, Input: t.Input, Thinking: t.Thinking}
}
