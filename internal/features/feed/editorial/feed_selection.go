package editorial

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"

	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	agent "github.com/dearsprout/sprout/internal/features/feed/production"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

func feedCoverageTool(ctx context.Context, input json.RawMessage) agent.Tool {
	var packet struct {
		Feed feeddata.Plan `json:"feed"`
	}
	_ = json.Unmarshal(input, &packet)
	return agent.Tool{Schema: llm.Tool{Name: "feed.search_coverage", Description: promptdata.Resolve(ctx, "tools/feed-search-coverage"), Parameters: llm.Schema(feedObject(map[string]any{"queries": map[string]any{"type": "array", "minItems": 1, "maxItems": 7, "items": map[string]any{"type": "string"}}}, "queries"))}, ReplaySafe: true, Run: func(_ context.Context, call rttool.Call) (string, error) {
		var args struct {
			Queries []string `json:"queries"`
		}
		if FeedDecode(call.Arguments, &args) != nil || len(args.Queries) < 1 || len(args.Queries) > 7 {
			return `{"error":"invalid_queries"}`, nil
		}
		var matches []feeddata.Coverage
		for _, entry := range packet.Feed.Coverage {
			text := strings.ToLower(FeedEncode(entry))
			for _, q := range args.Queries {
				if q = strings.TrimSpace(q); q != "" && len(q) <= 512 && strings.Contains(text, strings.ToLower(q)) {
					matches = append(matches, entry)
					break
				}
			}
		}
		return FeedEncode(map[string]any{"matches": matches, "coverage": packet.Feed.Coverage, "scope": "run_snapshot", "matching": "literal"}), nil
	}}
}

type FeedSelection struct {
	Selected []int               `json:"selected"`
	Flags    []FeedSelectionFlag `json:"flags"`
}
type FeedSelectionFlag struct {
	ID     int    `json:"id"`
	Defect string `json:"defect"`
}

type candidate struct {
	ID            int      `json:"candidate_id"`
	Story         int      `json:"-"`
	Unit          FeedUnit `json:"post"`
	FlagUnchanged bool     `json:"-"`
}

type candidateReview struct {
	candidate
	Audit  styleAudit `json:"style_audit"`
	Defect string     `json:"defect,omitempty"`
}

func parseSelection(raw json.RawMessage, count int) (FeedSelection, error) {
	var s FeedSelection
	if FeedDecode(string(raw), &s) != nil || s.Selected == nil || s.Flags == nil || len(s.Selected) > feeddata.MaxDrafts {
		return s, fieldError("selected/flags")
	}
	selected, flagged := map[int]bool{}, map[int]bool{}
	for _, id := range s.Selected {
		if id < 0 || id >= count || selected[id] {
			return s, fieldError("selected[].candidate_id")
		}
		selected[id] = true
	}
	for _, flag := range s.Flags {
		if !selected[flag.ID] || flagged[flag.ID] || strings.TrimSpace(flag.Defect) == "" {
			return s, fieldError("flags[].id/defect")
		}
		flagged[flag.ID] = true
	}
	return s, nil
}
func (r *Service) editEdition(ctx context.Context, model string, p feeddata.Plan, candidates []candidate) ([]candidate, error) {
	ctx = withFeedSeat(ctx, "editor", "editor")
	selection := NewFeedFile(ctx, "editor", "selection")
	selection.ValidateContent = func(raw json.RawMessage) error { _, err := parseSelection(raw, len(candidates)); return err }
	style := promptdata.Resolve(ctx, "feed/taste-guide")
	reviews := make([]candidateReview, len(candidates))
	for i, c := range candidates {
		reviews[i] = candidateReview{candidate: c, Audit: measureStyle(c.Unit)}
	}
	input := map[string]any{"stage": "select", "trigger": p.Trigger, "edition": p.Edition, "brief": p.Prompt, "taste": p.TasteNotes, "style": style, "recent": coverage(p, true), "candidates": reviews, "selection_file": selection.Path, "max": min(7, len(candidates))}
	def := agent.Definition{
		ID: "select", FilePath: selection.Path, Role: "editor", Model: model,
		System: instructions(ctx, "editor", "select"), Input: encoded(input),
		MaxAttempts: 3, SeatLimit: 6, Reserve: 2, MaxCalls: 10, Timeout: FeedStageBudget,
		Tools: append(selection.Tools(ctx, "select"), feedFinishTool(ctx)), TerminalTool: "feed.finish_step",
		Validate: func(v runagent.Item) (json.RawMessage, error) { return selection.submitInitial(ctx, v) },
		Retain: func(ctx context.Context) (json.RawMessage, error) {
			// An explicit empty selection is also a decision.
			if raw, err := selection.latest(ctx); err != nil || raw != nil {
				return raw, err
			}
			order := FeedSelection{Selected: []int{}, Flags: []FeedSelectionFlag{}}
			// Without an editorial decision, retain only the lead candidate.
			if len(candidates) > 0 {
				order.Selected = append(order.Selected, 0)
			}
			return encoded(order), nil
		},
	}
	raw, err := r.runFeedAgent(ctx, def)
	if err != nil {
		return nil, err
	}
	s, err := parseSelection(raw, len(candidates))
	if err != nil || len(s.Selected) == 0 {
		return nil, err
	}
	var selected []candidate
	for _, i := range s.Selected {
		selected = append(selected, candidates[i])
	}
	if len(s.Flags) == 0 {
		return selected, nil
	}
	f := NewFeedFile(ctx, "editor", "draft")
	f.editable = map[int]bool{}
	var repairs []candidateReview
	for _, flag := range s.Flags {
		f.editable[flag.ID] = true
		review := reviews[flag.ID]
		review.Defect = flag.Defect
		repairs = append(repairs, review)
	}
	a, err := f.Load(ctx)
	if err != nil {
		return nil, agentPersistenceError{err}
	}
	original := unitFile{}
	for _, c := range candidates {
		original.Units = append(original.Units, c.Unit)
	}
	if a.Revision == 0 {
		a.Revision = 1
		a.Content = encoded(original)
		if err = f.journal.Save(ctx, f.key, encoded(a)); err != nil {
			return nil, err
		}
	}
	f.ValidateContent = func(raw json.RawMessage) error {
		us, err := units(raw, len(candidates))
		if err != nil || len(us) != len(candidates) {
			return fieldError("posts")
		}
		for i, u := range us {
			if !f.editable[i] && FeedEncode(u) != FeedEncode(candidates[i].Unit) {
				return fieldError("candidate_id")
			}
			if !slices.Equal(addresses(u.Body), addresses(candidates[i].Unit.Body)) {
				return fieldError("body_md.links")
			}
		}
		return nil
	}
	def.ID = "repair"
	def.FilePath = f.Path
	def.Reserve = 0
	def.MaxAttempts = 2
	def.MaxCalls = 1
	def.DeferSubmission = true
	def.Retain = f.latest
	def.System = instructions(ctx, "editor", "repair")
	def.Input = encoded(map[string]any{"stage": "repair", "repairs": repairs, "style": style, "draft_file": f.Path})
	def.Tools = append(f.Tools(ctx, "repair"), f.finishTool(ctx))
	def.Validate = func(v runagent.Item) (json.RawMessage, error) { return f.Completion(ctx, v) }
	raw, err = r.runFeedAgent(ctx, def)
	if err != nil {
		return nil, err
	}
	us, err := units(raw, len(candidates))
	if err != nil {
		return nil, err
	}
	for i, id := range s.Selected {
		selected[i].FlagUnchanged = f.editable[id] && FeedEncode(selected[i].Unit) == FeedEncode(us[id])
		selected[i].Unit = us[id]
	}
	return selected, nil
}

func (u *FeedUnit) copyFields() map[string]*string {
	return map[string]*string{"kicker": &u.Kicker, "title": &u.Title, "body_md": &u.Body, "why_did_i_see_this": &u.Why}
}

func copyChangesSchema() map[string]any {
	fields := map[string]any{}
	for field := range new(FeedUnit).copyFields() {
		fields[field] = map[string]any{"type": "string"}
	}
	schema := feedObject(fields)
	schema["minProperties"] = 1
	return schema
}

// One tool call must cover the entire selection, including providers that
// emit only the first of several requested calls. The journal commits once.
func (f *FeedFile) repairTool(ctx context.Context) agent.Tool {
	changes := map[string]any{}
	for id := range f.editable {
		changes[strconv.Itoa(id)] = copyChangesSchema()
	}
	params := feedObject(map[string]any{"changes": feedObject(changes, slices.Sorted(maps.Keys(changes))...)}, "changes")
	return agent.Tool{
		Schema:     llm.Tool{Name: "feed.update_draft", Description: promptdata.Resolve(ctx, "feed/repair-tool"), Parameters: llm.Schema(params)},
		ReplaySafe: true,
		Run: func(ctx context.Context, c rttool.Call) (string, error) {
			return f.mutate(ctx, c, func(a feedArtifact) (json.RawMessage, string) {
				return f.repair(a, c.Arguments)
			})
		},
	}
}

func (f *FeedFile) repair(a feedArtifact, raw string) (json.RawMessage, string) {
	var args struct {
		Changes map[string]json.RawMessage `json:"changes"`
	}
	var doc unitFile
	if FeedDecode(raw, &args) != nil || len(args.Changes) == 0 || a.Revision == 0 || json.Unmarshal(a.Content, &doc) != nil {
		return nil, "invalid_arguments"
	}
	// Keep valid sibling edits if another patch changes a protected field
	// or loses a link. The caller records any unchanged flags.
	for i, u := range doc.Units {
		if !f.editable[i] {
			continue
		}
		var patch map[string]*string
		if json.Unmarshal(args.Changes[strconv.Itoa(i)], &patch) != nil || len(patch) == 0 {
			continue
		}
		fields := u.copyFields()
		valid := true
		for k, value := range patch {
			if fields[k] == nil || value == nil {
				valid = false
				break
			}
			*fields[k] = *value
		}
		if !valid || !slices.Equal(addresses(u.Body), addresses(doc.Units[i].Body)) {
			continue
		}
		if _, err := units(encoded(unitFile{[]FeedUnit{u}}), 1); err == nil {
			doc.Units[i] = u
		}
	}
	return encoded(doc), ""
}
func addresses(body string) []string {
	var urls []string
	scanLinks(body, func(u string) bool { urls = append(urls, u); return true })
	return urls
}
