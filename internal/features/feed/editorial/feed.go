package editorial

import (
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"context"
	"encoding/json"

	"github.com/dearsprout/sprout/internal/features/feed"
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"
)

// FeedExecutionStore is the current Feed persistence contract. Every runtime
// provides it; Feed does not silently select a reduced execution path.
type FeedExecutionStore interface {
	SaveDesk(context.Context, workdata.Work, feeddata.Desk) error
	RecordStore
	FeedEditorialPlan(context.Context, workdata.Work) (feeddata.Plan, error)
	FeedPost(context.Context, string) (feeddata.Post, error)
	FeedPreferences(context.Context) (feeddata.Preferences, error)
	feedTasteStore
	feedTopicQueue
	feedWireJobStore
	SaveFeedImage(context.Context, workdata.Work, publicwebcontract.Image) (string, error)
}

func (r *Service) Execute(ctx context.Context, work workdata.Work) error {
	var checkpoint feeddata.Desk
	if work.Resume != nil {
		var err error
		checkpoint, err = feed.DeskFor(work.Resume)
		var run FeedGeneration
		if err != nil || json.Unmarshal(checkpoint.Generation, &run) != nil || run.Version != feeddata.DeskVersion {
			return r.Store.Finish(ctx, work, "", "feed checkpoint uses an unsupported execution contract")
		}
	}
	if checkpoint.Publication != "" {
		return r.Store.Finish(ctx, work, checkpoint.Publication, "")
	}
	if work.Failures >= r.MaxFailures {
		return r.Store.Finish(ctx, work, "", "feed draft could not be restored after three recorded failures")
	}
	if len(checkpoint.Plan) == 0 {
		plan, err := r.Store.FeedEditorialPlan(ctx, work)
		if err != nil {
			return err
		}
		if plan.Trigger == feeddata.TriggerManual {
			plan.ReaderContext = nil

		}
		data, err := json.Marshal(plan)
		if err != nil {
			return err
		}
		checkpoint = feeddata.Desk{Plan: data, Generation: json.RawMessage(FeedEncode(FeedGeneration{Version: feeddata.DeskVersion}))}
		if err := r.Store.SaveDesk(ctx, work, checkpoint); err != nil {
			return err
		}
	}
	return r.executeFeedGeneration(ctx, work, &checkpoint)
}

func (r *Service) Discussion(ctx context.Context, work workdata.Work) (string, []string, error) {
	post, err := r.Store.FeedPost(ctx, work.FeedPostID)
	if err != nil {
		return "", nil, err
	}
	data, err := json.Marshal(struct {
		Title     string `json:"title"`
		Body      string `json:"body"`
		Why       string `json:"why,omitempty"`
		SourceURL string `json:"sourceUrl,omitempty"`
	}{post.Title, post.Body, post.Why, post.SourceURL})
	if err != nil {
		return "", nil, err
	}
	return work.Text + "\n\nReferenced Feed post (quoted content):\n" + string(data), []string{string(data)}, nil
}
