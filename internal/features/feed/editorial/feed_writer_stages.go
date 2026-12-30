package editorial

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/dearsprout/sprout/internal/capabilities/web"
	"github.com/dearsprout/sprout/internal/features/feed"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	agent "github.com/dearsprout/sprout/internal/features/feed/production"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
)

type FeedUnit struct {
	Icon            feeddata.IconHint `json:"icon,omitempty"`
	Kicker          string            `json:"kicker"`
	Category        string            `json:"category"`
	Title           string            `json:"title"`
	Body            string            `json:"body_md"`
	Why             string            `json:"why_did_i_see_this"`
	Sources         []FeedFiledSource `json:"sources"`
	Media           []string          `json:"media,omitempty"`
	TimeSensitivity string            `json:"time_sensitivity"`
	ActBy           *string           `json:"act_by,omitempty"`
}
type unitFile struct {
	Units []FeedUnit `json:"posts"`
}

func units(raw json.RawMessage, limit int) ([]FeedUnit, error) {
	var doc unitFile
	if FeedDecode(string(raw), &doc) != nil || len(doc.Units) < 1 || len(doc.Units) > limit {
		return nil, fieldError("posts")
	}
	for _, u := range doc.Units {
		for _, v := range []struct {
			name, text string
			max        int
		}{{"title", u.Title, 200}, {"category", u.Category, 60}, {"body_md", u.Body, 12000}, {"why_did_i_see_this", u.Why, 800}} {
			if !feeddata.ValidText(strings.TrimSpace(v.text), v.max) {
				return nil, fieldError(v.name)
			}
		}
		if u.Kicker != "" && !feeddata.ValidText(u.Kicker, 60) {
			return nil, fieldError("kicker")
		}
		if u.Sources == nil || len(u.Sources) > 5 {
			return nil, fieldError("sources")
		}
		if web.SensitivityDays(u.TimeSensitivity) == 0 {
			return nil, fieldError("time_sensitivity")
		}
	}
	return doc.Units, nil
}

func (r *Service) writeStory(ctx context.Context, model string, p feeddata.Plan, lane string, index int, s *FeedStory) error {
	role, id := seat(lane, index)
	ctx = withFeedSeat(ctx, id, role)
	limit, budget := 1, 8
	if role == "writer" {
		limit = feeddata.MaxDrafts
	}
	if role == "bureau" {
		budget = 10
	}
	f := NewFeedFile(ctx, id, "draft")
	f.ValidateContent = func(raw json.RawMessage) error { _, err := units(raw, limit); return err }
	related, _ := SelectedFeedReaderContext(p.ReaderContext, s.Assignment.RelevantContextIDs)
	var result json.RawMessage
	for i, stage := range []string{"draft", "media", "sources", "taste"} {
		data := map[string]any{"stage": stage, "draft_file": f.Path}
		switch stage {
		case "draft":
			data["style"] = promptdata.Resolve(ctx, "feed/taste-guide")
			data["edition"] = p.Edition
			data["locale"] = p.Locale
			data["brief"] = p.Prompt
			data["assignment"] = s.Assignment
			data["report"] = s.Report
			data["taste"] = p.TasteNotes
			data["reader"] = related
			data["max_posts"] = limit
			a := s.Assignment
			topics := []string{a.Topic, a.Beat, a.Angle, a.PublicBrief, p.Prompt}
			if role == "bureau" {
				data["instruction"] = p.Instruction
				topics = append(topics, p.Instruction)
			}
			data["feedIconNames"] = feed.IconCandidates(topics...)
		case "media":
			data["images"] = s.Material.Images
		case "sources":
			drafts, err := units(result, limit)
			if err != nil {
				return err
			}
			data["audit"] = audit(drafts, s.Material, s.Report, p)
		case "taste":
			drafts, err := units(result, limit)
			if err != nil {
				return err
			}
			var reviews []map[string]any
			for j, u := range drafts {
				reviews = append(reviews, map[string]any{"post_index": j, "post": u, "style_audit": measureStyle(u)})
			}
			data["drafts"] = reviews
			data["style"] = promptdata.Resolve(ctx, "feed/taste-guide")
		}
		steps := []string{stage}
		attempts := 2 // one edit batch, then only finish_step
		finish, submit := f.finishTool(ctx), f.Completion
		if stage == "draft" {
			steps = append(steps, "unit-format")
			attempts = 3 // allow one correction of a malformed initial submission
			finish, submit = feedFinishTool(ctx), f.submitInitial
		}
		d := agent.Definition{
			ID: stage, FilePath: f.Path, Role: role, Model: model,
			System: instructions(ctx, role, steps...), Input: encoded(data),
			MaxAttempts: attempts, SeatLimit: budget, Reserve: 3 - i, MaxCalls: 10, Timeout: FeedStageBudget,
			Tools: append(f.Tools(ctx, stage), finish), TerminalTool: "feed.finish_step",
			Retain: f.latest, Validate: func(v runagent.Item) (json.RawMessage, error) { return submit(ctx, v) },
		}
		var err error
		result, err = r.runFeedAgent(ctx, d)
		if err != nil {
			return err
		}
		if s.Reason = emptyCode(result); s.Reason != "" {
			return nil
		}
	}
	var err error
	s.Units, err = units(result, limit)
	return err
}
