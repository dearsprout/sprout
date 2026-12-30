package editorial

import (
	"context"
	"errors"
	"slices"

	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
)

func (r *Service) reviewDraft(ctx context.Context, d feeddata.Draft) error {
	a := r.Named(ctx, "feed")
	if a.ID == "" {
		a = r.Definition(ctx, WorkRecords(ctx).work)
	}
	for _, review := range a.ReviewOutput {
		decision, err := review(ctx, agent.OutputReview{Message: agent.Text("model", FeedEncode(d)).Message, Attempt: 1})
		if err != nil || decision.Verdict != hook.Next && decision.Verdict != hook.Allow {
			return errors.Join(agent.ErrReview, err)
		}
		if decision.Verdict == hook.Allow {
			break
		}
	}
	return nil
}
func (r *Service) cover(ctx context.Context, w workdata.Work, u FeedUnit, m material, d feeddata.Draft) string {
	if r.FeedImageReader == nil || len(u.Media) == 0 || len(d.Sources) == 0 {
		return ""
	}
	url := u.Media[0]
	if !slices.Contains(m.Images, url) || !publicweb.SafeImageURL(url) {
		return ""
	}
	image, err := r.FeedImageReader(ctx, url)
	if err != nil {
		return ""
	}
	id, _ := r.Store.SaveFeedImage(ctx, w, image)
	return id
}
