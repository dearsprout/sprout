package editorial

import (
	"context"

	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
)

func RegisterJobs(router *job.Router[workdata.Work], service func() *Service) {
	router.Register(feeddata.WorkKind, func(ctx context.Context, w workdata.Work) error { return service().Execute(ctx, w) })
	router.Register(feeddata.WireWorkKind, func(ctx context.Context, w workdata.Work) error { return service().PrepareWire(ctx, w) })
	router.Register(feeddata.TopicPlanWorkKind, func(ctx context.Context, w workdata.Work) error { return service().PlanTopics(ctx, w) })

}
