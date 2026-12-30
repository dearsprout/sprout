// Package observer evaluates private evidence, prepares proposals and selects opportunities.
package observer

import (
	"context"
	"encoding/json"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	webcap "github.com/dearsprout/sprout/internal/capabilities/web"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

type Store interface {
	Finish(context.Context, workdata.Work, string, string) error
	WorkPrompts(context.Context, string, string) (json.RawMessage, error)
	SaveObservation(context.Context, workdata.Work, json.RawMessage) error
}

type Service struct {
	role   string
	Store  Store
	Skills *skills.Catalog
	Tools  interface {
		ResearchInventory(context.Context) []proactivitydata.ResearchTool
	}
	Search      webcap.Searcher
	Reader      webcap.Reader
	BindAgent   func(context.Context, workdata.Work) context.Context
	Observe     func(context.Context, string, observation.Task) (llm.Response, error)
	MaxFailures int
}
