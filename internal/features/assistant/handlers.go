package assistant

import (
	"github.com/dearsprout/sprout/internal/features/feed/editorial"
	"github.com/dearsprout/sprout/internal/features/goals"
	"github.com/dearsprout/sprout/internal/features/ideas/daily"
	"github.com/dearsprout/sprout/internal/features/onboarding"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
)

func (r *Runtime) registerHandlers() {
	goals.RegisterJobs(r.handlers, r.store, maxWorkFailures, r.observe)
	daily.RegisterJobs(r.handlers, r.Observer)
	observer.RegisterJobs(r.handlers, r.Observer)
	editorial.RegisterJobs(r.handlers, r.Editorial)
	onboarding.RegisterJobs(r.handlers, r.store)
}
