// Package assistant coordinates persisted work claims and conversation execution.
package assistant

import (
	"context"
	"time"

	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	webcap "github.com/dearsprout/sprout/internal/capabilities/web"
	"github.com/dearsprout/sprout/internal/features/feed/editorial"
	"github.com/dearsprout/sprout/internal/features/identity"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runner "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type Store interface {
	assistantdata.Store
	editorial.FeedExecutionStore
	workPromptStore
	observer.Store
	Claim(context.Context, string, time.Duration) (workdata.Work, error)

	RecordWorkFailure(context.Context, workdata.Work) error
}

type Runtime struct {
	roleKey            func(workdata.Work) string
	definitions        func() Registry
	resolveDefinitions func(context.Context, prompt.Snapshot) (context.Context, Registry, error)
	entry              runner.Entry
	log                runner.RunLog

	authorizer      Authorizer
	prompts         *prompt.Catalog
	publicReader    func(context.Context, string) (publicwebcontract.Page, error)
	feedImageReader func(context.Context, string) (publicwebcontract.Image, error)
	store           Store
	handlers        *job.Router[workdata.Work]

	search    webcap.Searcher
	tools     assistantdata.Host
	skills    *skills.Catalog
	lease     time.Duration
	poll      time.Duration
	workers   int
	documents *identity.Documents
}

func New(entry runner.Entry, log runner.RunLog, roles map[string]assistantdata.Blueprint, key func(workdata.Work) string, store Store, catalogue *skills.Catalog, documents *identity.Documents, registry assistantdata.Host, authorizer Authorizer) *Runtime {
	if catalogue == nil {
		catalogue = &skills.Catalog{}
	}
	r := &Runtime{roleKey: key, entry: entry, log: log, authorizer: authorizer, store: store, skills: catalogue, documents: documents, tools: registry,
		lease: 20 * time.Second, poll: 250 * time.Millisecond, workers: 2}
	r.handlers = job.NewRouter[workdata.Work](key, nil)
	for id, bp := range roles {
		r.handlers.Register(id, r.roleJob(bp))
	}
	r.registerHandlers()
	return r
}

const maxWorkFailures = 3

func (r *Runtime) scheduler() job.Scheduler[workdata.Work] {
	return job.Scheduler[workdata.Work]{Queue: r.store, Execute: r.executeClaim, AfterSuccess: r.titleBackground,
		NewOwner: recorderr.NewID, ID: func(w workdata.Work) string { return w.ID }, Failures: func(w workdata.Work) int { return w.Failures },
		NoWork: job.ErrNoWork, LeaseLost: job.ErrLease, Lease: r.lease, Poll: r.poll, Workers: r.workers, MaxFailures: maxWorkFailures}
}
func (r *Runtime) Run(ctx context.Context) error {
	return r.scheduler().Run(ctx)
}
func (r *Runtime) worker(ctx context.Context, owner string) { r.scheduler().Worker(ctx, owner) }

// SetSearcher binds the instance retrieval service independently of the model.
func (r *Runtime) SetSearcher(search webcap.Searcher) { r.search = search }
