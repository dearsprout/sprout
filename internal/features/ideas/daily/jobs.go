package daily

import (
	"context"

	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
)

func RegisterJobs(router *job.Router[workdata.Work], service func() *observer.Service) {
	router.Register(ideasdata.WorkKind, func(ctx context.Context, w workdata.Work) error { return New(service()).Execute(ctx, w) })

}
