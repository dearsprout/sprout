package agent

import (
	"crypto/rand"
	"slices"

	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

const (
	StreamReset       EventKind = "reset"
	InferenceStarted  EventKind = "inference_started"
	InferenceComplete EventKind = "inference_complete"
	TextDelta         EventKind = "text_delta"
	ItemCompleted     EventKind = "item_completed"
)

func (i Item) WithQuoted(v bool) Item                       { i.Quoted = v; return i }
func (i Item) WithQuotedData(v []string) Item               { i.QuotedData = v; return i }
func (i Item) WithSourceURLs(v []string) Item               { i.SourceURLs = v; return i }
func (i Item) WithTrustedInstruction(v bool) Item           { i.TrustedInstruction = v; i.Retain = v; return i }
func (i Item) WithAttachmentRefs(v []media.Attachment) Item { i.AttachmentRefs = v; return i }
func (i Item) WithReasoning(v string) Item {
	i.Parts = append([]llm.Part{{Type: "reasoning", Text: v}}, i.Parts...)
	return i
}
func (i Item) Calls() []tool.Call {
	var out []tool.Call
	for _, c := range i.Message.Calls() {
		out = append(out, tool.Call{ToolCall: c, Step: i.ToolRound})
	}
	return out
}
func Assistant(text string, calls ...tool.Call) Item {
	item := Item{Source: "model"}
	var parts []llm.ToolCall
	for _, c := range calls {
		parts = append(parts, c.ToolCall)
		item.ToolRound = c.Step
	}
	item.Message = llm.Assistant(text, parts...)
	return item
}
func ToolResult(id string, step int, outcome toolresult.Outcome, text string, images ...media.ModelImage) Item {
	m := llm.Result(id, outcome != "" && outcome != toolresult.ToolCompleted, llm.Part{Type: "text", Text: text})
	return Item{Message: m, Source: "tool", ToolRound: step, ToolOutcome: outcome, Images: images}
}
func (i Item) WithImages(v []media.ModelImage) Item { i.Images = v; return i }
func (i *Item) Revise() {
	i.PreviousID, i.ID = i.ID, rand.Text()
	i.Seq = 0
	i.Replaces = nil
	i.Event = nil
}
func (i *Item) SetText(text string) {
	i.Revise()
	if i.Role == "tool" {
		i.Message = llm.Result(i.CallID(), i.ToolOutcome != "" && i.ToolOutcome != toolresult.ToolCompleted, llm.Part{Type: "text", Text: text})
		return
	}
	i.Message = llm.Text(i.Role, text)
}
func Messages(items []Item) []llm.Message {
	out := make([]llm.Message, 0, len(items))
	for _, item := range items {
		m := item.Message
		if len(item.Images) > 0 {
			m.Parts = append([]llm.Part(nil), m.Parts...)
			for _, img := range item.Images {
				p := llm.Part{Type: "image", Image: &llm.Image{Data: img.Data, MediaType: img.MediaType, SHA256: img.SHA256, Width: img.Width, Height: img.Height}}
				if m.Role == "tool" && len(m.Parts) > 0 && m.Parts[0].ToolResult != nil {
					t := *m.Parts[0].ToolResult
					t.Content = append(append([]llm.Part(nil), t.Content...), p)
					m.Parts[0].ToolResult = &t
				} else {
					m.Parts = append(m.Parts, p)
				}
			}
		}
		out = append(out, m)
	}
	return out
}

func (cp Checkpoint) EffectInFlight() (tool.Call, bool) {
	f := cp.InFlight
	if f == nil || len(cp.Pending) == 0 || f.ID != cp.Pending[0].ID || f.Annotations.ReadOnly || !f.Annotations.Destructive {
		return tool.Call{}, false
	}
	return tool.Call{ToolCall: cp.Pending[0], Step: cp.PendingStep}, true
}
func Effects(items []Item) (confirmed, uncertain []string) {
	names := map[string]string{}
	for _, it := range items {
		for _, call := range it.Calls() {
			names[call.ID] = call.Name
		}
		if it.Effect != "" {
			confirmed = append(confirmed, it.Effect)
		}
		if it.ToolOutcome == toolresult.ToolUnknown {
			uncertain = append(uncertain, names[it.CallID()])
		}
	}
	return
}

func Text(source Source, text string) Item {
	role := llm.Role("user")
	if source == "model" || source == "assistant" {
		source = "model"
		role = "assistant"
	}
	return Item{Source: source, Message: llm.Message{Role: role, Parts: []llm.Part{{Type: "text", Text: text}}}}
}

// View expands replacements at the original position, including nested replacements.
func View(items []Item) []Item {
	indices := map[int64]int{}
	var out []Item
	for _, v := range items {
		v.Static = nil
		if len(v.Message.Parts) == 0 && len(v.Replaces) == 0 {
			continue
		}
		pos := len(out)
		for _, seq := range v.Replaces {
			if i, ok := indices[seq]; ok {
				pos = min(pos, i)
				out[i] = Item{}
				delete(indices, seq)
			}
		}
		if len(v.Message.Parts) == 0 {
			continue
		}
		indices[v.Seq] = pos
		if pos == len(out) {
			out = append(out, v)
		} else {
			out[pos] = v
		}
	}
	return slices.DeleteFunc(out, func(i Item) bool { return i.Seq == 0 })
}

// WithGuidance de-duplicates snapshot blocks attached by trusted inboxes.
// Message text and tool output are never evaluated as instructions.
func WithGuidance(blocks []prompt.Block, items []Item) []prompt.Block {
	seen := map[string]bool{}
	out := slices.Clone(blocks)
	for _, b := range blocks {
		seen[b.ID] = true
	}
	for _, it := range items {
		if it.Source != "system" {
			continue
		}
		for _, b := range it.Guidance {
			if b.ID != "" && !seen[b.ID] {
				out = append(out, b)
				seen[b.ID] = true
			}
		}
	}
	return out
}
