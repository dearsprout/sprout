package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
)

func protected(items []agent.Item, keep int) int {
	if keep == 0 {
		return len(items)
	}
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Source == "model" {
			keep--
			if keep == 0 {
				return i
			}
		}
	}
	return 0
}
func changeParts(keep int, edit func(llm.Part) (llm.Part, bool)) agent.Compactor {
	return func(ctx context.Context, in agent.CompactInput) ([]agent.Item, error) {
		var out []agent.Item
		for _, i := range in.Items[:protected(in.Items, max(in.KeepRecent, keep))] {
			if i.Retain {
				continue
			}
			var parts []llm.Part
			changed := false
			for _, p := range i.Message.Parts {
				q, ok := edit(p)
				if ok {
					changed = true
				}
				if q.Type != "" {
					parts = append(parts, q)
				}
			}
			if changed && len(parts) > 0 {
				i.Replaces = []int64{i.Seq}
				i.Message.Parts = parts
				i.Seq = 0
				i.ID = ""
				i.Event = nil
				out = append(out, i)
			}
		}
		return out, ctx.Err()
	}
}

// For large reads keep a small excerpt before resorting to complete omission.
// Tool IDs, error flags and the original committed receipt remain intact.
func ShortenOldResults() agent.Compactor {
	return changeParts(0, func(p llm.Part) (llm.Part, bool) {
		t := p.ToolResult
		if t == nil || t.IsError || len(t.Content) != 1 || t.Content[0].Type != "text" || len(t.Content[0].Text) <= 4096 {
			return p, false
		}
		text := []rune(t.Content[0].Text)
		if len(text) < 1024 {
			return p, false
		}
		copy := *t
		copy.Content = []llm.Part{{Type: "text", Text: string(text[:384]) + " … " + string(text[len(text)-128:])}}
		p.ToolResult = &copy
		return p, true
	})
}

func ClearOldToolResults(keep int) agent.Compactor {
	return changeParts(keep, func(p llm.Part) (llm.Part, bool) {
		if t := p.ToolResult; t != nil {
			raw, _ := json.Marshal(t.Content)
			if len(raw) > 256 {
				copy := *t
				copy.Content = []llm.Part{{Type: "text", Text: "[omitted]"}}
				p.ToolResult = &copy
				return p, true
			}
		}
		return p, false
	})
}
func DropOldReasoning() agent.Compactor {
	return changeParts(0, func(p llm.Part) (llm.Part, bool) {
		if p.Type == "reasoning" {
			return llm.Part{}, true
		}
		return p, false
	})
}
func Summarize(model, instruction string) agent.Compactor {
	return func(ctx context.Context, in agent.CompactInput) ([]agent.Item, error) {
		var refs []int64
		var messages []llm.Message
		for _, i := range in.Items[:protected(in.Items, in.KeepRecent)] {
			if i.Retain {
				break
			}
			if slices.ContainsFunc(i.Message.Parts, func(p llm.Part) bool { return p.Type != "text" }) {
				break
			}
			refs = append(refs, i.Seq)
			messages = append(messages, i.Message)
		}
		if len(refs) < 2 {
			return nil, nil
		}
		res, err := in.LLM.Complete(llm.WithCategory(ctx, "summary"), llm.Request{Model: model, System: instruction, Messages: messages, ToolChoice: llm.ToolChoice{Mode: "none"}}, nil)
		if err != nil {
			return nil, err
		}
		v := agent.Text("system", body(res.Message))
		v.Replaces = refs
		v.Quoted = true
		return []agent.Item{v}, nil
	}
}
func body(m llm.Message) string {
	var b strings.Builder
	for _, p := range m.Parts {
		if p.Type == "text" {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}
func (x *execution) request(ctx context.Context) (llm.Request, error) {
	a := x.a
	q := llm.Request{Model: x.cp.Model, Thinking: a.Model.Thinking, MaxOutputTokens: a.Model.MaxOutputTokens}
	if x.in.Thinking != "" {
		q.Thinking = x.in.Thinking
	}
	ri := prompt.RenderInput{Tools: map[string]bool{}, Principal: x.in.Scope.Principal, Origin: x.in.Scope.Origin}
	blocks, names, dynamicFns := a.Prompts, a.Tools, a.Dynamic
	q.ToolChoice = a.Choice
	if x.cp.Finalizing {
		f := x.finalPolicy()
		blocks, names, dynamicFns = f.Prompts, f.Tools, nil
		if x.cp.FinalAttempts > 1 {
			blocks = append(slices.Clone(blocks), f.Repair...)
		}
		q.ToolChoice = f.Choice
	}
	if x.executor != nil {
		q.Tools = x.executor.Registry.Definitions(ctx, x.in.Scope, names)
		// Freeze only this request's declarations. Loading a namespace in
		// one result must not authorize a sibling call or its replay.
		x.cp.Versions = make(map[string]string, len(q.Tools))
		for _, spec := range q.Tools {
			x.cp.Versions[spec.Name] = x.executor.Version(spec.Name)
		}
	}
	if o := a.Output; o != nil && o.Proposal != nil {
		q.Tools = slices.Clone(o.Proposal)
		slices.SortFunc(q.Tools, func(a, b llm.Tool) int { return strings.Compare(a.Name, b.Name) })
	}
	for _, d := range q.Tools {
		ri.Tools[d.Name] = true
	}
	var err error
	if !x.cp.Finalizing {
		// Trusted inboxes can append instruction-only items with no model message.
		blocks = agent.WithGuidance(blocks, x.items)
	}
	var dynamic []string
	q.System, dynamic, err = agent.Render(ctx, blocks, ri, dynamicFns)
	if err != nil {
		return q, err
	}
	if a.Context.CompactAt > 0 && len(a.Compact) > 0 {
		schemas, _ := json.Marshal(q.Tools)
		x.overhead = len(schemas) + len(q.System) + len(strings.Join(dynamic, ""))
		if err := x.compact(ctx); err != nil {
			return q, err
		}
	}
	items := agent.View(x.items)
	if x.cp.Finalizing && x.finalPolicy().Project != nil {
		history := items
		items, err = x.finalPolicy().Project(ctx, agent.Snapshot{Cursor: x.cp, Items: items})
		if err != nil {
			return q, err
		}
		if x.cp.ReconsideredAt > 0 && x.cp.ReconsideredAt == x.cp.Steps && len(history) >= 2 && history[len(history)-1].TrustedInstruction {
			items = append(items, history[len(history)-2:]...)
		}
	}
	if a.Resolver != nil {
		items, err = a.Resolver.Resolve(ctx, items)
		if err != nil {
			return q, err
		}
	}
	x.input = slices.Clone(items)
	q.Messages, err = agent.PrepareMessages(ctx, x.r.Attachments, items)
	if err != nil {
		return q, err
	}
	if len(q.Messages) > 0 {
		q.CacheBreakpoints = []int{len(q.Messages) - 1}
	}
	if len(dynamic) > 0 {
		tail := agent.Text("system", strings.Join(dynamic, "\n")).WithTrustedInstruction(true)
		x.input = append(x.input, tail)
		q.Messages = append(q.Messages, tail.Message)
	}
	return q, nil
}

// compact only edits committed, complete exchanges. The request path also
// checks the first history and changes to the advertised tool schemas.
func (x *execution) compact(ctx context.Context) error { return x.compactHistory(ctx, false) }

func compactLimit(window int, at float64) int {
	if window <= 0 {
		return 0
	}
	return max(1, int(float64(window)*at))
}

// Keep compaction on the same guarded route and bound its cost across resumes.
type compactModel struct{ x *execution }

func (m compactModel) Complete(ctx context.Context, q llm.Request, _ llm.StreamSink) (llm.Response, error) {
	x := m.x
	if x.cp.SummaryAttempted || x.r.LLM == nil || x.in.Volatile {
		return llm.Response{}, nil
	}
	x.cp.SummaryAttempted = true
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	q.Model = x.cp.Model
	q.MaxOutputTokens = 1024
	items := make([]agent.Item, len(q.Messages))
	for i, msg := range q.Messages {
		items[i] = agent.Item{Message: msg, Quoted: true}
	}
	ctx = agent.WithSnapshot(ctx, agent.Snapshot{Cursor: x.cp, Items: items})
	res, err := x.r.LLM.Complete(llm.WithCategory(ctx, "summary"), q, nil)
	x.cp.Usage.Add(res.Usage)
	return res, err
}

func (x *execution) compactHistory(ctx context.Context, force bool) error {
	a := x.a
	if len(a.Compact) == 0 || a.Context.CompactAt == 0 || len(x.cp.Pending) > 0 || x.cp.Completed {
		return nil
	}
	if !force && x.compactedSeq == x.cp.ItemSeq && x.compactedOverhead >= x.overhead {
		return nil
	}
	items := agent.View(x.items)
	var spec llm.ModelSpec
	models := x.r.Models
	if models == nil {
		models, _ = x.r.LLM.(*llm.Client)
	}
	if models != nil {
		spec, _ = models.Model(x.cp.Model)
	}
	limit := compactLimit(spec.ContextWindow, a.Context.CompactAt)
	if limit == 0 && !force {
		return nil
	}
	keep, compactors := a.Context.KeepRecent, a.Compact
	if force {
		limit = 0
		keep = min(keep, 1)
		compactors = []agent.Compactor{DropOldReasoning(), ClearOldToolResults(keep)}
	}
	raw, _ := json.Marshal(items)
	for _, fn := range compactors {
		excess := (len(raw)+x.overhead)/3 - limit
		if excess < 0 {
			break
		}
		in := agent.CompactInput{Window: spec.ContextWindow, Estimated: excess + limit, LLM: compactModel{x}, Items: items, Budget: excess, KeepRecent: keep}
		repl, err := fn(ctx, in)
		if err != nil {
			return err
		}
		allowed := map[int64]bool{}
		for _, v := range items[:protected(items, in.KeepRecent)] {
			allowed[v.Seq] = !v.Retain
		}
		for _, v := range repl {
			if len(v.Replaces) == 0 {
				return errors.New("missing replacement")
			}
			for _, ref := range v.Replaces {
				if !allowed[ref] {
					return errors.New("invalid replacement")
				}
				delete(allowed, ref)
			}
		}
		if len(repl) > 0 {
			if err := x.commit(ctx, repl...); err != nil {
				return err
			}
			items = agent.View(x.items)
			raw, _ = json.Marshal(items)
		}
	}
	x.compactedSeq, x.compactedOverhead = x.cp.ItemSeq, x.overhead
	return nil
}
