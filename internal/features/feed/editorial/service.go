// Package editorial plans, researches, validates and publishes editions.
package editorial

import (
	"context"
	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
	webcap "github.com/dearsprout/sprout/internal/capabilities/web"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	harness "github.com/dearsprout/sprout/internal/runtime/agent/retry"
	web "github.com/dearsprout/sprout/internal/shared/publicweb"
)

type Store interface {
	FeedExecutionStore
	Finish(context.Context, workdata.Work, string, string) error
}
type Service struct {
	Store           Store
	Search          webcap.Searcher
	PublicReader    func(context.Context, string) (web.Page, error)
	FeedImageReader func(context.Context, string) (web.Image, error)

	ReadDocument func(persona.PersonaDocumentID) (persona.PersonaDocument, error)

	Entry          agent.Entry
	Log            agent.RunLog
	Named          func(context.Context, string) agent.Agent
	Definition     func(context.Context, workdata.Work) agent.Agent
	RecoveryNotice func(context.Context, harness.RetryClass) string
	MaxFailures    int
}
