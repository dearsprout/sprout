package editorial

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/dearsprout/sprout/internal/features/feed"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	agent "github.com/dearsprout/sprout/internal/features/feed/production"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
)

func (r *Service) FeedWireAvailable() bool { return r.feedRetrievalAvailable() }

func (r *Service) GenerateFeedWire(ctx context.Context, w workdata.Work, p feeddata.WirePlan, emit func(feeddata.WireDraft) error) (string, error) {
	if !r.FeedWireAvailable() && len(feed.ParseSubscriptions(p.Feed.Prompt)) == 0 {
		return "source_unavailable", nil
	}
	ctx = context.WithValue(ctx, RecordsKey{}, WorkRecords(ctx))
	if p.Feed.Edition == nil {
		day, _ := feed.NewEdition(time.Now(), "UTC")
		p.Feed.Edition = &day
	}
	b, err := newReading(ctx, "wire_desk", p.Feed)
	if err != nil {
		return "", err
	}
	topics, err := r.readFeedTopics(ctx, p.Feed)
	if err != nil {
		return "", err
	}
	recent := coverage(p.Feed, false)
	seen := newCoverage(p.Feed.Coverage)
	var delivered []feeddata.WireDraft
	raw, err := b.records.Load(ctx, "wire/cards")
	if err != nil {
		return "", err
	}
	if len(raw) > 0 {
		if err = json.Unmarshal(raw, &delivered); err != nil {
			return "", err
		}
	}
	for _, d := range delivered {
		seen.duplicate(d.Draft)
	}
	var storeErr error
	finalize := agent.Tool{Schema: llm.Tool{Name: "feed.finalize_post", Description: promptdata.Resolve(ctx, "tools/feed-finalize-post"), Parameters: llm.Schema(feedObject(map[string]any{"post": map[string]any{"type": "object"}}, "post"))}, ReplaySafe: true, Run: func(ctx context.Context, c tool.Call) (string, error) {
		if storeErr != nil {
			return "", storeErr
		}
		if len(delivered) >= feeddata.MaxWireUnits {
			return `{"error":"limit"}`, nil
		}
		var args struct {
			Post FeedUnit `json:"post"`
		}
		if FeedDecode(c.Arguments, &args) != nil {
			return `{"error":"post"}`, nil
		}
		u := args.Post
		if _, err := units(encoded(unitFile{[]FeedUnit{u}}), 1); err != nil {
			return FeedEncode(map[string]string{"error": err.Error()}), nil
		}
		d, stripped, err := u.publish(b.state.Material, p.Feed.Edition.At)
		if err != nil || r.reviewDraft(ctx, d) != nil {
			return `{"error":"invalid_post"}`, nil
		}
		key, digest := feeddata.WireSourceKey(d.SourceURL), publicweb.Digest([]byte(d.Body))
		if seen.duplicate(d) || slices.Contains(p.PriorBodies[key], digest) {
			return `{"error":"duplicate_story"}`, nil
		}
		d.CoverID, d.ExtraImageIDs = r.covers(ctx, w, u, b.state.Material, d)
		published := feeddata.WireDraft{Draft: d, SourceKey: key, BodyDigest: digest}
		if storeErr = emit(published); storeErr != nil {
			return "", storeErr
		}
		delivered = append(delivered, published)
		storeErr = b.records.Save(ctx, "wire/cards", encoded(delivered))
		return FeedEncode(map[string]any{"published": len(delivered), "stripped": stripped}), storeErr
	}}
	tools := append(b.tools(ctx, r), finalize, feedFinishTool(ctx))
	input := map[string]any{"stage": "wire", "edition": p.Feed.Edition, "brief": p.Feed.Prompt, "public_topics": topics.Questions, "taste": p.Feed.TasteNotes, "recent": recent, "max_posts": feeddata.MaxWireUnits, "locale": p.Feed.Locale, "supplied_urls": b.state.Material.URLs}
	var subjects []string
	for _, q := range topics.Questions {
		subjects = append(subjects, q.Subject)
	}
	input["feedIconNames"] = feed.IconCandidates(append(subjects, p.Feed.Prompt)...)
	ctx = withFeedSeat(ctx, "wire_desk", "wire_desk")
	_, err = r.runFeedAgent(ctx, agent.Definition{ID: "wire", Role: "wire_desk", Model: p.Model, System: instructions(ctx, "wire_desk", "web", "unit-format", "taste-guide"), Input: encoded(input), Timeout: FeedStageBudget, MaxAttempts: 18, MaxCalls: 48, Tools: tools, TerminalTool: "feed.finish_step", Validate: func(v runagent.Item) (json.RawMessage, error) { return output(v) }})
	if storeErr != nil {
		return "interrupted", storeErr
	}
	if ctx.Err() != nil || feedAgentInfrastructureError(ctx, err) {
		return "interrupted", errors.Join(ctx.Err(), err)
	}
	if len(delivered) > 0 {
		return "complete", nil
	}
	if err != nil {
		return "failed", err
	}
	return "quiet", nil
}
