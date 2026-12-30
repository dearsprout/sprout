package assistant

import (
	"context"
	"errors"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/shared/quota"
)

func (r *Runtime) executeClaim(parent context.Context, w workdata.Work) error {
	if !w.Background {
		return r.execute(parent, w)
	}
	ctx, cancel := quota.Interruptible(parent)
	defer cancel()
	err := r.execute(ctx, w)
	var pause *quota.Pause
	if !errors.As(context.Cause(ctx), &pause) {
		return err
	}
	store, ok := r.store.(interface {
		PauseWork(context.Context, workdata.Work, string) error
	})
	if !ok {
		return pause
	}
	if err = store.PauseWork(parent, w, pause.Provider); err != nil {
		return err
	}
	return job.ErrLease
}

func (r *Runtime) titleBackground(ctx context.Context, w workdata.Work) {
	r.titleSideChat(quota.Background(ctx, nil), w)
}
