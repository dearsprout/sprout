package editorial

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/features/feed"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	agent "github.com/dearsprout/sprout/internal/features/feed/production"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	retry "github.com/dearsprout/sprout/internal/runtime/agent/retry"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	multiagent "github.com/dearsprout/sprout/internal/runtime/subagent"
)

type FeedGeneration struct {
	Version        int          `json:"version"`
	Lane           string       `json:"lane"`
	Warnings       []string     `json:"warnings,omitempty"`
	TerminalReason string       `json:"terminalReason,omitempty"`
	StageMetrics   []feedMetric `json:"stageMetrics,omitempty"`
	TastePrepared  bool         `json:"tastePrepared"`
	Picked         bool         `json:"picked"`
	Researched     bool         `json:"researched"`
	Written        bool         `json:"written"`
	Stories        []FeedStory  `json:"stories,omitempty"`
}
type FeedStory struct {
	Assignment FeedAssignment  `json:"assignment"`
	Report     json.RawMessage `json:"report,omitempty"`
	Material   material        `json:"material,omitempty"`
	Units      []FeedUnit      `json:"units,omitempty"`
	Draft      *feeddata.Draft `json:"draft,omitempty"`
	Reason     string          `json:"reason,omitempty"`
	Warnings   []string        `json:"warnings,omitempty"`
}

func (r *Service) executeFeedGeneration(ctx context.Context, work workdata.Work, cp *feeddata.Desk) error {
	var plan feeddata.Plan
	var run FeedGeneration
	if json.Unmarshal(cp.Plan, &plan) != nil || json.Unmarshal(cp.Generation, &run) != nil || run.Version != feeddata.DeskVersion {
		return r.Store.Finish(ctx, work, "", "invalid feed desk")
	}
	err := r.GenerateFeed(ctx, work, cp, plan, &run)
	if err == nil {
		return r.Store.Finish(ctx, work, cp.Publication, "")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var failure feedGenerationError
	if errors.As(err, &failure) {
		return r.Store.Finish(ctx, work, "", failure.Error())
	}
	return err
}

type feedGenerationError string

func (e feedGenerationError) Error() string { return string(e) }

func (r *Service) GenerateFeed(ctx context.Context, work workdata.Work, cp *feeddata.Desk, plan feeddata.Plan, run *FeedGeneration) error {
	ctx = r.withFeedAgents(ctx, work)
	metrics := &feedMetrics{items: run.StageMetrics}
	ctx = context.WithValue(ctx, feedMetricsKey{}, metrics)
	run.Lane = plan.ScheduledLane
	if plan.Trigger == feeddata.TriggerManual {
		run.Lane = "bureau"
	} else if plan.Trigger == feeddata.TriggerVisit {
		run.Lane = feeddata.LanePulse
	} else if run.Lane == "" {
		run.Lane = feeddata.LaneEdition
	}
	save := func() error {
		j := WorkRecords(ctx)
		j.mu.Lock()
		defer j.mu.Unlock()
		if j.err != nil {
			return j.err
		}
		run.StageMetrics = metrics.snapshot()
		cp.Generation = json.RawMessage(FeedEncode(run))
		return r.Store.SaveDesk(ctx, work, *cp)
	}
	finish := func(reason string, drafts []feeddata.Draft) error {
		run.TerminalReason = reason
		if !modelFailure(reason) {
			if drafts == nil {
				drafts = []feeddata.Draft{}
			}
			run.Written = true
			cp.Publication = FeedEncode(feeddata.Publication{Drafts: drafts})
		}
		if err := save(); err != nil {
			return err
		}
		if modelFailure(reason) {
			return feedGenerationError(reason)
		}
		return nil
	}
	fail := func(err error) error {
		if feedAgentInfrastructureError(ctx, err) {
			return err
		}
		return finish(failureCode(err), nil)
	}
	if !run.TastePrepared {
		if err := r.prepareFeedTaste(ctx, work, &plan); err != nil {
			if retry.TerminalReason(err) != "" {
				return fail(err)
			}
			var modelErr feedTasteModelError
			if !errors.As(err, &modelErr) {
				return err
			}
			run.warn("taste_preparation_failed")
		}
		if plan.Edition == nil {
			edition, _ := feed.NewEdition(time.Now(), "UTC")
			plan.Edition = &edition
		}
		for i := range plan.Coverage {
			c := &plan.Coverage[i]
			text := []rune(strings.Join(strings.Fields(c.Body), " "))
			c.Summary = string(text[:min(len(text), 240)])
		}
		run.TastePrepared = true
		cp.Plan = json.RawMessage(FeedEncode(plan))
		if err := save(); err != nil {
			return err
		}
	}
	if run.Lane != "bureau" {
		current, err := r.feedBriefCurrent(ctx, plan)
		if err != nil {
			return err
		}
		if !current {
			return finish("preferences_changed", nil)
		}
		if !r.feedRetrievalAvailable() && len(feed.ParseSubscriptions(plan.Prompt)) == 0 {
			run.warn("search_unavailable")
			return finish("search_unavailable", nil)
		}
	}
	if run.Lane == feeddata.LaneWire {
		reason, err := r.GenerateFeedWire(ctx, work, feeddata.WirePlan{Feed: plan, Model: work.Model}, func(feeddata.WireDraft) error { return nil })
		if err != nil {
			return fail(err)
		}
		if reason == "source_unavailable" {
			return finish("search_unavailable", nil)
		}
		raw, err := WorkRecords(ctx).Load(ctx, "wire/cards")
		if err != nil {
			return err
		}
		var cards []feeddata.WireDraft
		if len(raw) == 0 {
			return finish("no_new_story", nil)
		}
		if err = json.Unmarshal(raw, &cards); err != nil {
			return err
		}
		var drafts []feeddata.Draft
		for _, c := range cards {
			run.Stories = append(run.Stories, FeedStory{Draft: &c.Draft})
			drafts = append(drafts, c.Draft)
		}
		return finish("", drafts)
	}
	if !run.Picked {
		stories, err := r.assign(ctx, work.Model, plan, run.Lane)
		if err != nil {
			return fail(err)
		}
		run.Stories, run.Picked = stories, true
		if err := save(); err != nil {
			return err
		}
	}
	if len(run.Stories) == 0 {
		return finish("no_new_story", nil)
	}
	if !run.Researched {
		if err := run.parallel(ctx, func(i int, s *FeedStory) error {
			return r.gather(ctx, work.Model, plan, run.Lane, i, s)
		}); err != nil {
			return err
		}
		run.Researched = true
		if err := save(); err != nil {
			return err
		}
	}
	if !run.Written {
		if err := run.parallel(ctx, func(i int, s *FeedStory) error {
			return r.writeStory(ctx, work.Model, plan, run.Lane, i, s)
		}); err != nil {
			return err
		}
		run.Written = true
		if err := save(); err != nil {
			return err
		}
	}
	var candidates []candidate
	for i, s := range run.Stories {
		for _, u := range s.Units {
			candidates = append(candidates, candidate{ID: len(candidates), Story: i, Unit: u})
		}
	}
	if len(candidates) == 0 {
		return finish(run.emptyReason(), nil)
	}
	if run.Lane == feeddata.LaneEdition {
		selected, err := r.editEdition(ctx, work.Model, plan, candidates)
		if err != nil {
			return fail(err)
		}
		if len(selected) == 0 {
			return finish("editor_declined", nil)
		}
		candidates = selected
	}
	var published []FeedStory
	var drafts []feeddata.Draft
	seen := newCoverage(plan.Coverage)
	for _, item := range candidates {
		if item.FlagUnchanged {
			run.warn("editor_flag_unchanged")
		}
		story := run.Stories[item.Story]
		draft, stripped, err := item.Unit.publish(story.Material, plan.Edition.At)
		if stripped {
			run.warn("unobserved_url_stripped")
		}
		if err != nil {
			run.warn("invalid_draft")
			continue
		}
		if seen.duplicate(draft) {
			run.warn("duplicate_story")
			continue
		}
		for _, id := range story.Assignment.RelevantContextIDs {
			if parts := strings.SplitN(id, ":", 3); len(parts) == 3 && parts[0] == "goal" {
				draft.GroundedIn = append(draft.GroundedIn, feeddata.Grounding{Kind: "goal", ID: parts[2]})
			}
		}
		if err := r.reviewDraft(ctx, draft); err != nil {
			run.warn("content_rejected")
			continue
		}
		draft.CoverID, draft.ExtraImageIDs = r.covers(ctx, work, item.Unit, story.Material, draft)
		published = append(published, FeedStory{Assignment: story.Assignment, Draft: &draft})
		drafts = append(drafts, draft)
	}
	if len(drafts) == 0 {
		if slices.Contains(run.Warnings, "invalid_draft") || slices.Contains(run.Warnings, "content_rejected") {
			return finish("model_error", nil)
		}
		return finish("duplicate_story", nil)
	}
	run.Stories = published
	return finish("", drafts)
}
func (run *FeedGeneration) warn(code string) {
	if code != "" && !slices.Contains(run.Warnings, code) {
		run.Warnings = append(run.Warnings, code)
	}
}

func (run *FeedGeneration) parallel(ctx context.Context, step func(int, *FeedStory) error) error {
	indices := make([]int, len(run.Stories))
	for i := range indices {
		indices[i] = i
	}
	stories, err := multiagent.Map(ctx, 7, indices, func(ctx context.Context, i int) (FeedStory, error) {
		s := run.Stories[i]
		if s.Reason == "" {
			if e := step(i, &s); e != nil {
				if feedAgentInfrastructureError(ctx, e) {
					return s, e
				}
				s.Reason = failureCode(e)
			}
		}
		return s, ctx.Err()
	})
	if err != nil {
		return err
	}
	run.Stories = stories
	for _, s := range stories {
		if s.Reason != "no_new_story" {
			run.warn(s.Reason)
		}
		for _, code := range s.Warnings {
			run.warn(code)
		}
	}
	return nil
}
func (run *FeedGeneration) emptyReason() string {
	for _, s := range run.Stories {
		if modelFailure(s.Reason) {
			return s.Reason
		}
	}
	for _, s := range run.Stories {
		if s.Reason != "" && s.Reason != "no_new_story" {
			return s.Reason
		}
	}
	return "no_new_story"
}
func modelFailure(reason string) bool {
	return strings.HasPrefix(reason, "model_") || reason == "budget_exhausted" || reason == "cancelled" ||
		reason == retry.QuotaExhausted || reason == retry.RetryAfterExceeded
}
func failureCode(err error) string {
	if reason := retry.TerminalReason(err); reason != "" {
		return reason
	}
	var http *llm.HTTPError
	var route *llm.RouteError
	var proto *llm.ProtocolError
	var provider *llm.ProviderError
	var timeout interface{ Timeout() bool }
	switch {
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout():
		return "model_timeout"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, agent.ErrBudget):
		return "budget_exhausted"
	case errors.As(err, &proto):
		return "model_error"
	case errors.As(err, &http) || errors.As(err, &provider) || errors.As(err, &route):
		return "model_unavailable"
	}
	return "model_error"
}
func feedAgentInfrastructureError(ctx context.Context, err error) bool {
	var persist agentPersistenceError
	var logErr *runagent.PersistenceError
	return ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.As(err, &logErr) || errors.As(err, &persist) || errors.Is(err, job.ErrLease) || errors.Is(err, agent.ErrContract) || errors.Is(err, agent.ErrUncertain)
}
