package editorial

import (
	"context"
	"encoding/json"

	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
	"github.com/dearsprout/sprout/internal/features/feed"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	webdata "github.com/dearsprout/sprout/internal/features/web/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	retry "github.com/dearsprout/sprout/internal/runtime/agent/retry"
)

func FeedTopicComposerPrompt(ctx context.Context) string {
	return promptdata.Resolve(ctx, "feed/topic-composer")
}

type feedTopicStore interface {
	FeedTopicPlan(context.Context, feeddata.TopicPlanKey) ([]feeddata.PublicQuestion, error)
	SaveFeedTopicPlan(context.Context, workdata.Work, feeddata.TopicPlan) error
}

type feedTopicQueue interface {
	feedTopicStore
	FeedPreferences(context.Context) (feeddata.Preferences, error)
	QueueFeedTopicPlan(context.Context, feeddata.TopicPlan, []string) error
}

func (r *Service) QueueFeedTopicPlan(ctx context.Context, candidates []string) error {
	store := r.Store
	if len(candidates) == 0 || !r.feedRetrievalAvailable() {
		return nil
	}
	reviewed, err := r.currentFeedTopics(ctx, store)
	if err != nil || len(reviewed.Questions) == 0 {
		return err
	}
	return store.QueueFeedTopicPlan(ctx, reviewed, candidates)
}

func (r *Service) currentFeedTopics(ctx context.Context, store feedTopicQueue) (feeddata.TopicPlan, error) {
	preferences, err := store.FeedPreferences(ctx)
	if err != nil {
		return feeddata.TopicPlan{}, err
	}
	return r.reviewFeedTopics(feeddata.Plan{Prompt: preferences.Prompt, PromptRevision: preferences.Revision}), nil
}

func (r *Service) PlanTopics(ctx context.Context, work workdata.Work) error {
	store := r.Store
	if !r.feedRetrievalAvailable() {
		return r.Store.Finish(ctx, work, "", "feed topic planning is unavailable")
	}
	if work.Failures >= r.MaxFailures {
		return r.Store.Finish(ctx, work, "", "feed topic plan could not be restored after three recorded failures")
	}
	reviewed, err := r.currentFeedTopics(ctx, store)
	if err != nil {
		return err
	}
	if len(reviewed.Questions) == 0 || reviewed.Key.WorkInput() != work.Text {
		return r.Store.Finish(ctx, work, "", "")
	}
	ctx = r.withFeedAgents(ctx, work)
	if _, err := r.prepareReviewedFeedTopics(ctx, work, reviewed, store); err != nil {
		if code := retry.TerminalReason(err); code != "" && ctx.Err() == nil {
			return r.Store.Finish(ctx, work, "", code)
		}
		return err
	}
	return r.Store.Finish(ctx, work, "", "")
}

func (r *Service) reviewFeedTopics(plan feeddata.Plan) feeddata.TopicPlan {
	var testimony string
	if r.ReadDocument != nil {
		if memory, err := r.ReadDocument(persona.MemoryDocument); err == nil {
			testimony = memory.Markdown
		}
	}
	return feed.ReviewTopicPlan(plan.Prompt, testimony, plan.PromptRevision == 0)
}

func (r *Service) prepareReviewedFeedTopics(ctx context.Context, work workdata.Work, reviewed feeddata.TopicPlan, store feedTopicQueue) (feeddata.TopicPlan, error) {
	saved, err := store.FeedTopicPlan(ctx, reviewed.Key)
	if err != nil {
		return reviewed, err
	}
	if reviewed.Approves(saved) {
		reviewed.Questions = saved
		return reviewed, nil
	}
	// Composition is separate from assignments and retrieval. Its request
	// contains only the local public projection, never the raw brief or memory.
	composed, err := r.composeFeedTopics(ctx, work.Model, reviewed)
	if err == nil {
		reviewed.Questions = composed
	} else if feedAgentInfrastructureError(ctx, err) || retry.TerminalReason(err) != "" {
		return reviewed, err
	}
	current, err := r.currentFeedTopics(ctx, store)
	if err != nil || current.Key != reviewed.Key {
		return reviewed, err
	}
	// If planning was unavailable, keep the safe deterministic plan as a
	// durable fallback for these inputs rather than repeatedly spending tokens.
	return reviewed, store.SaveFeedTopicPlan(ctx, work, reviewed)
}

func (r *Service) composeFeedTopics(ctx context.Context, model string, reviewed feeddata.TopicPlan) ([]feeddata.PublicQuestion, error) {
	type candidate struct {
		Number int    `json:"subject"`
		Name   string `json:"name"`
	}
	input := struct {
		Subjects []candidate `json:"subjects"`
		Angles   []string    `json:"angles"`
	}{Angles: reviewed.PublicTopicAngles()}
	for index, subject := range reviewed.Subjects {
		input.Subjects = append(input.Subjects, candidate{Number: index + 1, Name: subject})
	}
	var result json.RawMessage
	if err := r.generateRoleJSON(ctx, "topic_planner", model, FeedTopicComposerPrompt(ctx), input, &result); err != nil {
		return nil, err
	}
	return reviewed.ParseTopicComposition(result)
}

func (r *Service) readFeedTopics(ctx context.Context, plan feeddata.Plan) (feeddata.TopicPlan, error) {
	reviewed := r.reviewFeedTopics(plan)
	store := r.Store
	if len(reviewed.Questions) == 0 {
		if !plan.AllowColdTopics {
			reviewed.Questions = nil
		}
		return reviewed, nil
	}
	saved, err := store.FeedTopicPlan(ctx, reviewed.Key)
	if err == nil && reviewed.Approves(saved) {
		reviewed.Questions = saved
	} else if !plan.AllowColdTopics {
		reviewed.Questions = nil
	}
	return reviewed, err
}

func (r *Service) feedBriefCurrent(ctx context.Context, plan feeddata.Plan) (bool, error) {
	preferences, err := r.Store.FeedPreferences(ctx)
	return err == nil && preferences.Revision == plan.PromptRevision, err
}

func (r *Service) feedSearchAvailable() bool {
	return webdata.SearchAvailable(r.Search, workdata.Work{Submission: workdata.Submission{Kind: workdata.KindFeed}})
}

func (r *Service) feedRetrievalAvailable() bool {
	return r.PublicReader != nil && r.feedSearchAvailable()
}
