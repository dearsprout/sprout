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
func (r *Service) covers(ctx context.Context, w workdata.Work, u FeedUnit, m material, d feeddata.Draft) (string, []string) {
	if r.FeedImageReader == nil || len(d.Sources) == 0 {
		return "", nil
	}
	var ids []string
	seen := map[string]bool{}
	for _, url := range u.Media {
		if len(seen) >= 3 || ctx.Err() != nil {
			break
		}
		if seen[url] || !slices.Contains(m.Images, url) || !publicweb.SafeImageURL(url) {
			continue
		}
		seen[url] = true
		image, err := r.FeedImageReader(ctx, url)
		if err != nil {
			continue
		}
		id, err := r.Store.SaveFeedImage(ctx, w, image)
		if err == nil && id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return "", nil
	}
	return ids[0], ids[1:]
}
