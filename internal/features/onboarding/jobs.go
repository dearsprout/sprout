package onboarding

import (
	"context"
	"errors"

	onboardingdata "github.com/dearsprout/sprout/internal/features/onboarding/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
)

func RegisterJobs(router *job.Router[workdata.Work], jobs any) {
	router.Register(onboardingdata.OnboardingTourWorkKind, func(ctx context.Context, w workdata.Work) error {
		if store, ok := jobs.(interface {
			HandoffOnboardingTour(context.Context, workdata.Work) error
		}); ok {
			return store.HandoffOnboardingTour(ctx, w)
		}
		return errors.New("onboarding handoff store unavailable")
	})
}
