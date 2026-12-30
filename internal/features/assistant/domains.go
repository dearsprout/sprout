package assistant

import (
	"context"

	"github.com/dearsprout/sprout/internal/features/feed/editorial"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	web "github.com/dearsprout/sprout/internal/shared/publicweb"
)

func (r *Runtime) SetPublicReader(reader func(context.Context, string) (web.Page, error)) {
	r.publicReader = reader
}
func (r *Runtime) SetFeedImageReader(reader func(context.Context, string) (web.Image, error)) {
	r.feedImageReader = reader
}
func (r *Runtime) editorialRole(ctx context.Context, name string) agent.Agent {
	if r.definitions == nil {
		return agent.Agent{}
	}
	defs := r.captured(ctx)
	if name == "feed_planning" {
		feed, summary := defs["feed"], defs["activity"].Agent
		if feed.FeedPlanningModel.Ref != "" {
			summary.Model = feed.FeedPlanningModel
			return summary
		}
		if feed.Agent.Model.Runtime == "" && summary.Model.Runtime == "" {
			return summary
		}
		return feed.Agent
	}
	return defs[name].Agent
}

func (r *Runtime) Editorial() *editorial.Service {
	s := &editorial.Service{Store: r.store, Search: r.search, PublicReader: r.publicReader, FeedImageReader: r.feedImageReader, Entry: r.entry, Log: r.log, Named: r.editorialRole, Definition: r.definition, RecoveryNotice: modelRecoveryNotice, MaxFailures: maxWorkFailures}
	if r.documents != nil {
		s.ReadDocument = r.documents.ReadPersonaDocument
	}
	return s
}
func (r *Runtime) Observer() *observer.Service {
	return &observer.Service{Store: r.store, Search: r.search, Reader: r.publicReader, Skills: r.skills, Tools: r.tools, Observe: r.observe, BindAgent: r.bindAgent, MaxFailures: maxWorkFailures}
}
