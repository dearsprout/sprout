package editorial

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/dearsprout/sprout/internal/capabilities/web"
	"github.com/dearsprout/sprout/internal/features/feed"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	agent "github.com/dearsprout/sprout/internal/features/feed/production"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const maxTopicRunes = 240

type FeedAssignment struct {
	Beat               string   `json:"beat"`
	PublicBrief        string   `json:"public_brief,omitempty"`
	Topic              string   `json:"topic,omitempty"`
	Angle              string   `json:"angle,omitempty"`
	RelevantContextIDs []string `json:"relevantContextIds,omitempty"`
}

type fieldError string

func (e fieldError) Error() string { return string(e) }
func (e fieldError) CompletionFeedback() json.RawMessage {
	return json.RawMessage(FeedEncode(map[string]string{"error": "invalid_field", "field": string(e)}))
}
func output(v runagent.Item) (json.RawMessage, error) {
	var a struct {
		Output json.RawMessage `json:"output"`
	}
	if len(v.Calls()) != 1 || v.Calls()[0].Name != "feed.finish_step" || FeedDecode(v.Calls()[0].Arguments, &a) != nil || len(a.Output) == 0 || a.Output[0] != '{' {
		return nil, fieldError("output")
	}
	return a.Output, nil
}
func encoded(v any) json.RawMessage { return json.RawMessage(FeedEncode(v)) }
func coverage(plan feeddata.Plan, full bool) []feeddata.Coverage {
	out := slices.Clone(plan.Coverage)
	for i := range out {
		if !full || !feed.PublishedWithinDay(plan.Edition, out[i].PublishedAt) {
			out[i].Body = ""
		}
	}
	return out
}

// SourceURL in a snapshot omits query parameters. The first filed source
// preserves the primary address, including article IDs in the query.
func primaryURL(c feeddata.Coverage) string {
	u := web.Canonical(c.SourceURL)
	if len(c.Sources) != 0 {
		first := web.Canonical(c.Sources[0].URL)
		if base, _, _ := strings.Cut(first, "?"); u == "" || base == u {
			return first
		}
	}
	return u
}

func pulseCoverage(plan feeddata.Plan, full bool) []feeddata.Coverage {
	out := coverage(plan, full)
	first := make(map[string]*feeddata.Coverage)
	for i := range out {
		c := &out[i]
		if !feed.PublishedWithinDay(plan.Edition, c.PublishedAt) {
			continue
		}
		c.Topic = feed.CoverageTopic(*c, plan.TasteNotes)
		key := titleKey(c.Topic)
		if key == "" {
			continue
		}
		if first[key] == nil {
			first[key] = c
		}
		group := first[key]
		group.TopicCount24h++
		if u := primaryURL(*c); u != "" {
			addDistinct(&group.TopicPrimaryURLs24h, u)
		}
	}
	return out
}

func (r *Service) assign(ctx context.Context, model string, p feeddata.Plan, lane string) ([]FeedStory, error) {
	if lane == "bureau" {
		return []FeedStory{{Assignment: FeedAssignment{Beat: "bureau"}}}, nil
	}
	if lane == feeddata.LaneWire {
		return []FeedStory{{Assignment: FeedAssignment{Beat: "web"}}}, nil
	}
	beats := []string{"web"}
	if len(feed.ParseSubscriptions(p.Prompt)) > 0 {
		beats = append(beats, "rss")
	}
	role, limit := "assignment_desk", 4
	if lane == feeddata.LanePulse {
		role, limit = "pulse_picker", 2
		p.ReaderContext = nil
		p.Coverage = pulseCoverage(p, false)
	} else {
		p.Coverage = coverage(p, false)
	}
	body := encoded(map[string]any{"feed": p, "beats": beats})
	tools := []agent.Tool{feedFinishTool(ctx)}
	if role == "assignment_desk" {
		tools = append(tools, feedCoverageTool(ctx, body))
	}
	parse := func(raw json.RawMessage) ([]FeedStory, error) {
		var out struct {
			Beat        string           `json:"beat"`
			Reason      string           `json:"reason"`
			Interest    string           `json:"interest"`
			Assignments []FeedAssignment `json:"assignments"`
		}
		if FeedDecode(string(raw), &out) != nil {
			return nil, fieldError("output")
		}
		if out.Reason == "no_new_story" && (role == "pulse_picker" || out.Beat == "" && len(out.Assignments) == 0) {
			return nil, nil
		}
		if role == "pulse_picker" {
			if !slices.Contains(beats, out.Beat) || strings.TrimSpace(out.Reason) == "" {
				return nil, fieldError("beat/reason")
			}
			return []FeedStory{{Assignment: FeedAssignment{Beat: out.Beat, Topic: out.Interest, Angle: out.Reason}}}, nil
		}
		if out.Assignments == nil || len(out.Assignments) > 7 {
			return nil, fieldError("assignments")
		}
		var stories []FeedStory
		for _, a := range out.Assignments {
			if !slices.Contains(beats, a.Beat) || !feeddata.ValidText(a.Topic, maxTopicRunes) || !feeddata.ValidText(a.Angle, 600) || len(a.PublicBrief) > 2000 {
				return nil, fieldError("assignments[].beat/topic/angle")
			}
			if _, ok := SelectedFeedReaderContext(p.ReaderContext, a.RelevantContextIDs); !ok {
				return nil, fieldError("relevantContextIds")
			}
			stories = append(stories, FeedStory{Assignment: a})
		}
		return stories, nil
	}
	raw, err := r.runFeedAgent(ctx, agent.Definition{ID: role, Role: role, Model: model, System: instructions(ctx, role), Input: body, MaxAttempts: limit, MaxCalls: 8, Timeout: FeedStageBudget, Tools: tools, TerminalTool: "feed.finish_step", Validate: func(v runagent.Item) (json.RawMessage, error) {
		raw, err := output(v)
		if err != nil {
			return nil, err
		}
		_, err = parse(raw)
		return raw, err
	}})
	if err != nil {
		return nil, err
	}
	if !json.Valid(raw) {
		return nil, recorderr.ErrInvalid
	}
	return parse(raw)
}
