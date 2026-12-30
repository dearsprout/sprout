package observer

import (
	"context"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
)

func RegisterJobs(router *job.Router[workdata.Work], service func() *Service) {
	router.Register(workdata.KindProactivity, func(ctx context.Context, w workdata.Work) error { return service().Execute(ctx, w) })

}
