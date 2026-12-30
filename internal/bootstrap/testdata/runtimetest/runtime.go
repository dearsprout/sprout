// Package runtimetest assembles the in-process engine for tests outside bootstrap.
package runtimetest

import (
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/engine/builtin"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

func New(model llm.Provider, log agent.RunLog) *builtin.Runner {
	return builtin.NewRunner(builtin.Deps{LLM: model, Log: log})
}
