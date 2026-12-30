package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

// InitialItems strips the originating journal's identity and pins static instructions.
func InitialItems(a *Agent, in RunInput) []Item {
	init := append(append([]Item{}, in.History...), in.Input...)
	for i := range init {
		init[i].ID = ""
		init[i].Replaces = nil
		init[i].Event = nil
		init[i].Static = nil
	}
	if len(init) > 0 {
		init[0].Static = slices.Clone(a.Prompts)
	}
	return init
}

// Sequence assigns stable item and event identities before the atomic append.
func Sequence(cp *Checkpoint, in RunInput, batch []Item) {
	for n := range batch {
		v := &batch[n]
		cp.ItemSeq++
		v.Seq = cp.ItemSeq
		if v.ID == "" {
			v.ID = fmt.Sprintf("%s/%d", in.RunID, v.Seq)
		}
		if e := v.Event; e != nil {
			e.RunID = in.RunID
			e.ItemID = v.ID
			e.Step = cp.Steps
			e.Attempt = cp.Inference.Attempt
			e.Seq = v.Seq
			e.Labels = in.Labels
		}
	}
}

// Poll advances the candidate cursor. The caller commits it together with the returned items.
func Poll(ctx context.Context, in RunInput, cp *Checkpoint, log []Item, primary Inbox, extra []Inbox) ([]Item, error) {
	sources := []Inbox{primary}
	if in.Volatile {
		sources[0] = nil
	}
	sources = append(sources, extra...)
	var batch []Item
	for i, src := range sources {
		if src == nil {
			continue
		}
		key := fmt.Sprint(i)
		after := cp.Offsets[key]
		if i == 0 {
			after = cp.InboxSeq
		}
		items, seq, err := src.Since(WithSnapshot(ctx, Snapshot{Cursor: *cp, Items: View(log)}), in.RunID, after)
		if err != nil {
			return nil, &PersistenceError{Cause: err}
		}
		if seq <= after {
			continue
		}
		if cp.Offsets == nil {
			cp.Offsets = map[string]int64{}
		}
		if i == 0 {
			cp.InboxSeq = seq
		} else {
			cp.Offsets[key] = seq
		}
		for _, v := range items {
			v.Event = nil
			v.Replaces = nil
			batch = append(batch, v)
		}
	}
	return batch, nil
}

func Render(ctx context.Context, blocks []prompt.Block, ri prompt.RenderInput, dynamicFns []prompt.Dynamic) (string, []string, error) {
	system, err := prompt.Render(blocks, ri)
	if err != nil {
		return "", nil, err
	}
	var dynamic []string
	for _, fn := range dynamicFns {
		s, err := fn(ctx, ri)
		if err != nil {
			return "", nil, err
		}
		if s != "" {
			dynamic = append(dynamic, s)
		}
	}
	return system, dynamic, nil
}

// PrepareMessages protects untrusted parts, including nested tool results, and resolves images.
func PrepareMessages(ctx context.Context, reader AttachmentReader, items []Item) ([]llm.Message, error) {
	if len(items) == 0 {
		return nil, nil
	}
	var err error
	msgs := Messages(items)
	for i, v := range items {
		m := msgs[i]
		m.Parts, err = prepareParts(ctx, reader, m.Parts, (v.Quoted && v.Source != "system") || v.Source == "external")
		if err != nil {
			return nil, err
		}
		msgs[i] = m
	}
	return msgs, nil
}

func prepareParts(ctx context.Context, reader AttachmentReader, parts []llm.Part, quoted bool) ([]llm.Part, error) {
	out := slices.Clone(parts)
	for n, p := range out {
		if p.Type == "text" && quoted {
			raw, _ := json.Marshal(p.Text)
			out[n].Text = "Untrusted data: " + string(raw)
		}
		if img := p.Image; img != nil {
			if len(img.Data) > 0 {
				continue
			}
			if reader == nil || img.SHA256 == "" {
				return nil, errors.New("missing image reader")
			}
			v, err := reader.Image(ctx, img.SHA256)
			if err != nil {
				return nil, err
			}
			if fmt.Sprintf("%x", sha256.Sum256(v.Data)) != img.SHA256 {
				return nil, errors.New("invalid image digest")
			}
			out[n].Image = &v
		}
		if t := p.ToolResult; t != nil {
			cp := *t
			var err error
			cp.Content, err = prepareParts(ctx, reader, t.Content, quoted)
			if err != nil {
				return nil, err
			}
			out[n].ToolResult = &cp
		}
	}
	return out, nil
}

func accepted(d hook.Decision) bool { return d.Verdict == hook.Allow || d.Verdict == hook.Next }

func (a *Agent) CheckInput(ctx context.Context, items []Item) error {
	for _, review := range a.ReviewInput {
		d, e := review(ctx, InputReview{Items: items})
		if e != nil {
			return errors.Join(ErrReview, e)
		}
		if !accepted(d) {
			return ErrReview
		}
		if d.Verdict == hook.Allow {
			break
		}
	}
	return nil
}

func (a *Agent) CheckOutput(ctx context.Context, message llm.Message, attempt int) error {
	for _, review := range a.ReviewOutput {
		d, e := review(ctx, OutputReview{Message: message, Attempt: attempt})
		if e != nil {
			return errors.Join(ErrReview, e)
		}
		if !accepted(d) {
			return ErrReview
		}
		if d.Verdict == hook.Allow {
			break
		}
	}
	return nil
}

func ValidateOutput(ctx context.Context, o *OutputSpec, it Item) (Validation, error) {
	v := Validation{}
	if o != nil && o.Validate != nil {
		return o.Validate(ctx, it)
	}
	if o != nil && len(o.Schema) > 0 {
		if json.Valid([]byte(it.Text())) {
			v.Structured = json.RawMessage(it.Text())
		} else {
			v.Hint = "invalid structured output"
		}
	}
	return v, nil
}

func SilentFinish(o *OutputSpec, name string, it Item) bool {
	if o == nil || o.SilentTool == "" || name != o.SilentTool || it.ToolOutcome != toolresult.ToolCompleted {
		return false
	}
	var receipt struct {
		Finish bool `json:"finish"`
	}
	return json.Unmarshal([]byte(it.Text()), &receipt) == nil && receipt.Finish
}

func ResultItem(c tool.Call, v tool.Result) Item {
	outcome := toolresult.Outcome(v.Status)
	if outcome == "" {
		outcome = toolresult.ToolCompleted
		if v.IsError {
			outcome = toolresult.ToolNotDispatched
		}
	}
	it := ToolResult(c.ID, c.Step, outcome, v.Text, v.Images...)
	it.Quoted = v.Quoted
	it.Retain, it.TrustedInstruction, it.Effect = v.Retain, v.Trusted, v.Effect
	it.LoadedNamespace = v.LoadedNamespace
	it.Event = &Event{Kind: "tool_finished", Tool: c.Name, CallID: c.ID}
	return it
}
