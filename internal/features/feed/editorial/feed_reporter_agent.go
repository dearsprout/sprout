package editorial

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	agent "github.com/dearsprout/sprout/internal/features/feed/production"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

type FeedFinding struct {
	Synthesis string            `json:"synthesis"`
	Sources   []FeedFiledSource `json:"sources"`
	Media     []string          `json:"media,omitempty"`
}
type FeedFiledSource struct {
	URL         string  `json:"url"`
	Title       string  `json:"title"`
	PublishedAt *string `json:"published_at"`
}

func validateReport(content []byte) error {
	var report struct {
		Findings []FeedFinding `json:"findings"`
	}
	if err := FeedDecode(string(content), &report); err != nil || len(report.Findings) == 0 {
		var mismatch *json.UnmarshalTypeError
		if errors.As(err, &mismatch) && slices.Contains(strings.Split(mismatch.Field, "."), "media") {
			return fieldError("findings[].media (string[])")
		}
		return fieldError("findings")
	}
	for _, f := range report.Findings {
		if strings.TrimSpace(f.Synthesis) == "" || len(f.Synthesis) > 16000 {
			return fieldError("findings[].synthesis")
		}
		if len(f.Sources) == 0 || len(f.Sources) > 4 {
			return fieldError("findings[].sources")
		}
		if len(f.Media) > 8 {
			return fieldError("findings[].media")
		}
	}
	return nil
}

func seat(lane string, index int) (string, string) {
	switch lane {
	case "bureau":
		return "bureau", "bureau"
	case feeddata.LanePulse:
		return "correspondent", "correspondent"
	default:
		return "writer", fmt.Sprintf("writer-%d", index)
	}
}
func emptyCode(raw json.RawMessage) string {
	var result struct {
		Reason string `json:"reason"`
	}
	if FeedDecode(string(raw), &result) == nil && (result.Reason == "no_new_story" || result.Reason == "window_empty") {
		return result.Reason
	}
	return ""
}

func outputTool(ctx context.Context, description string, schema map[string]any) agent.Tool {
	return agent.Tool{Schema: llm.Tool{
		Name: "feed.finish_step", Description: promptdata.Resolve(ctx, description),
		Parameters: llm.Schema(feedObject(map[string]any{"output": schema}, "output")),
	}, ReplaySafe: true}
}

func notesTool(ctx context.Context, pulse bool) agent.Tool {
	fields := map[string]any{
		"notes":  map[string]any{"type": "string", "minLength": 1},
		"reason": map[string]any{"type": "string", "enum": []string{"no_new_story", "window_empty"}},
	}
	if pulse {
		fields["topic"] = map[string]any{"type": "string", "minLength": 1, "maxLength": maxTopicRunes}
	}
	schema := feedObject(fields)
	schema["oneOf"] = []map[string]any{{"required": []string{"notes"}}, {"required": []string{"reason"}}}
	return outputTool(ctx, "feed/notes-tool", schema)
}

func submitNotes(v runagent.Item, pulse bool) (json.RawMessage, error) {
	raw, err := output(v)
	if err != nil {
		return raw, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, fieldError("output")
	}
	if value, ok := fields["topic"]; ok {
		var topic string
		if !pulse || json.Unmarshal(value, &topic) != nil || !feeddata.ValidText(topic, maxTopicRunes) || strings.TrimSpace(topic) == "" {
			return nil, fieldError("output.topic")
		}
		delete(fields, "topic")
	}
	if fields["reason"] != nil {
		// An empty submission never changes the original assignment.
		reason := encoded(fields)
		if emptyCode(reason) == "" {
			return nil, fieldError("output.reason")
		}
		return reason, nil
	}
	var notes string
	if len(fields) != 1 || json.Unmarshal(fields["notes"], &notes) != nil || strings.TrimSpace(notes) == "" {
		return nil, fieldError("output.notes")
	}
	return raw, nil
}

// Only public assignments cross into reporting. Context references remain
// on the desk until the separate writer receives its selected reader signals.
func (r *Service) gather(ctx context.Context, model string, p feeddata.Plan, lane string, index int, s *FeedStory) error {
	role, id := seat(lane, index)
	if lane == feeddata.LaneEdition {
		role, id = "reporter", fmt.Sprintf("reporter-%d", index)
	}
	if lane == feeddata.LaneWire {
		return nil
	}
	b, err := newReading(ctx, id, p)
	if err != nil {
		return agentPersistenceError{err}
	}
	ctx = withFeedSeat(ctx, id, role)
	if role == "bureau" && len(b.state.Material.URLs) == 0 {
		lookup, e := r.commission(ctx, model, p)
		if e != nil || !lookup {
			return e
		}
	}
	a := s.Assignment
	a.RelevantContextIDs = nil
	input := map[string]any{"stage": "research", "edition": p.Edition, "locale": p.Locale, "assignment": a, "supplied_urls": b.state.Material.URLs}
	tools := b.tools(ctx, r)
	def := agent.Definition{
		ID: "research", Role: role, Model: model, System: instructions(ctx, role, "web"),
		Timeout: FeedStageBudget, MaxAttempts: 8, MaxCalls: 24, TerminalTool: "feed.finish_step",
	}
	if role == "reporter" {
		input["brief"] = a.PublicBrief
		f := NewFeedFile(ctx, id, "report")
		def.FilePath = f.Path
		input["report_file"] = f.Path
		tools = append(tools, f.Tools(ctx, "report")...)
		def.Tools = append(tools, feedFinishTool(ctx))
		def.Validate = func(v runagent.Item) (json.RawMessage, error) { return f.submitInitial(ctx, v) }
		def.Retain = f.latest
	} else {
		pulse := lane == feeddata.LanePulse
		def.Tools = append(tools, notesTool(ctx, pulse))
		def.Validate = func(v runagent.Item) (json.RawMessage, error) { return submitNotes(v, pulse) }
		if role == "bureau" {
			input["instruction"] = p.Instruction
			def.MaxAttempts, def.SeatLimit, def.Reserve = 5, 10, 5
		} else {
			input["brief"] = a.Topic
			input["recent"] = pulseCoverage(p, true)
			if p.PulseFacts != nil {
				input["published24h"] = p.Published24h
				if len(p.RecentMisses) > 0 {
					input["recentMisses"] = p.RecentMisses
				}
			}
			input["taste"] = p.TasteNotes
			input["signals"] = p.Feedback
		}
	}
	def.Input = encoded(input)
	raw, err := r.runFeedAgent(ctx, def)
	b.conclude(s, emptyCode(raw))
	if err != nil {
		return err
	}
	if s.Reason == "" {
		if lane == feeddata.LanePulse {
			var result struct{ Topic string }
			if err := json.Unmarshal(raw, &result); err != nil {
				return err
			}
			if result.Topic != "" {
				s.Assignment.Topic = strings.TrimSpace(result.Topic)
			}
		}
		s.Report = raw
	}
	return nil
}

func (r *Service) commission(ctx context.Context, model string, p feeddata.Plan) (bool, error) {
	var choice struct {
		Lookup *bool `json:"lookup"`
	}
	parse := func(raw json.RawMessage) error {
		if FeedDecode(string(raw), &choice) != nil || choice.Lookup == nil {
			return fieldError("output.lookup")
		}
		return nil
	}
	input := encoded(map[string]any{"stage": "commission", "instruction": p.Instruction, "edition": p.Edition})
	finish := outputTool(ctx, "feed/commission", feedObject(map[string]any{"lookup": map[string]any{"type": "boolean"}}, "lookup"))
	raw, err := r.runFeedAgent(ctx, agent.Definition{ID: "commission", Role: "bureau", Model: model, System: instructions(ctx, "bureau", "commission"), Input: input, MaxAttempts: 2, MaxCalls: 1, SeatLimit: 10, Reserve: 8, Timeout: FeedStageBudget, Tools: []agent.Tool{finish}, TerminalTool: "feed.finish_step", Validate: func(v runagent.Item) (json.RawMessage, error) {
		raw, err := output(v)
		if err != nil {
			return nil, err
		}
		return raw, parse(raw)
	}})
	if err != nil {
		return false, err
	}
	if err = parse(raw); err != nil {
		return false, err
	}
	return *choice.Lookup, nil
}
