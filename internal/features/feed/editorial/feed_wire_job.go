package editorial

import (
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"context"
	"encoding/json"
	"errors"

	"github.com/dearsprout/sprout/internal/features/feed"
	retry "github.com/dearsprout/sprout/internal/runtime/agent/retry"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type feedWireJobStore interface {
	FeedWireJob(context.Context, workdata.Work) (feeddata.WireJob, error)
	AppendFeedWireJob(context.Context, workdata.Work, feeddata.WireDraft) error
}

func (r *Service) PrepareWire(ctx context.Context, work workdata.Work) error {
	store := r.Store
	job, err := store.FeedWireJob(ctx, work)
	if err != nil {
		return err
	}
	if job.Reason != "" {
		return r.Store.Finish(ctx, work, job.Reason, "")
	}
	if job.Units == feeddata.MaxWireUnits {
		return r.Store.Finish(ctx, work, "complete", "")
	}
	if work.Failures >= r.MaxFailures {
		return r.Store.Finish(ctx, work, "", "wire job retry limit reached")
	}
	job.Plan.Feed.AllowColdTopics = !job.Plan.UseCachedTopics
	var cp feeddata.Desk
	if work.Resume != nil {
		cp, err = feed.DeskFor(work.Resume)
		var frozen feeddata.WirePlan
		if err != nil || json.Unmarshal(cp.Plan, &frozen) != nil {
			return recorderr.ErrInvalid
		}
		frozen.PriorBodies = job.Plan.PriorBodies
		job.Plan = frozen
	} else {
		body, _ := json.Marshal(job.Plan)
		cp = feeddata.Desk{Plan: body}
	}
	ctx = r.withFeedAgents(ctx, work)

	if err := r.Store.SaveDesk(ctx, work, cp); err != nil {
		return err
	}
	generation, cancel := context.WithDeadline(ctx, job.Deadline)
	defer cancel()
	if len(cp.Generation) == 0 {
		if err := r.prepareFeedTaste(generation, work, &job.Plan.Feed); err != nil {
			if code := retry.TerminalReason(err); code != "" && ctx.Err() == nil {
				return r.Store.Finish(ctx, work, "", code)
			}
			return err
		}
		body, _ := json.Marshal(job.Plan)
		cp.Plan = body
		cp.Generation = json.RawMessage(`{"tastePrepared":true}`)
		if err := r.Store.SaveDesk(ctx, work, cp); err != nil {
			return err
		}
	}
	reason, err := r.GenerateFeedWire(generation, work, job.Plan, func(draft feeddata.WireDraft) error {
		return store.AppendFeedWireJob(generation, work, draft)
	})
	if ctx.Err() != nil {
		return ctx.Err() // Runtime shutdown or a lost lease leaves the batch recoverable.
	}
	switch {
	case generation.Err() != nil || errors.Is(err, recorderr.ErrConflict):
		reason = "interrupted"
	case feedAgentInfrastructureError(ctx, err):
		return err
	case err != nil:
		if code := retry.TerminalReason(err); code != "" {
			return r.Store.Finish(ctx, work, "", code)
		}
		return r.Store.Finish(ctx, work, "", "wire generation failed")
	}
	return r.Store.Finish(ctx, work, reason, "")
}
