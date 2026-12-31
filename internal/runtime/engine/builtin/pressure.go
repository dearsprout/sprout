package builtin

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

// Re-evaluate pressure after each committed stage. The agent's CompactAt
// controls the first stage, including opt-out for external runtimes.
func WindowCompactors(prompt func(context.Context) string) []agent.Compactor {
	return []agent.Compactor{cleanHistory, func(ctx context.Context, in agent.CompactInput) ([]agent.Item, error) {
		if in.Estimated < compactLimit(in.Window, .70) {
			return nil, nil
		}
		return ShortenOldResults()(ctx, in)
	}, func(ctx context.Context, in agent.CompactInput) ([]agent.Item, error) {
		if in.Estimated < compactLimit(in.Window, .85) || in.LLM == nil {
			return nil, nil
		}
		return summarizeResults(ctx, in, prompt)
	}}
}

func resultText(i agent.Item) string {
	if i.Role != "tool" || len(i.Images) > 0 || len(i.Message.Parts) != 1 {
		return ""
	}
	t := i.Message.Parts[0].ToolResult
	if t == nil || t.IsError || len(t.Content) != 1 || t.Content[0].Type != "text" {
		return ""
	}
	return t.Content[0].Text
}

func cleanHistory(ctx context.Context, in agent.CompactInput) ([]agent.Item, error) {
	out, err := DropOldReasoning()(ctx, in)
	if err != nil {
		return nil, err
	}
	end := protected(in.Items, in.KeepRecent)
	seen := map[string]bool{}
	for n := len(in.Items) - 1; n >= 0; n-- {
		i := in.Items[n]
		text := resultText(i)
		if len(text) < 512 {
			continue
		}
		if seen[text] && n < end && !i.Retain {
			seq := i.Seq
			i.SetText("[duplicate]")
			i.Replaces = []int64{seq}
			out = append(out, i)
		}
		seen[text] = true
	}
	return out, nil
}

// Preserve the tool/result pairs. Never turn untrusted tool text into
// instructions or replace user messages, images, retained receipts or errors.
func summarizeResults(ctx context.Context, in agent.CompactInput, prompt func(context.Context) string) ([]agent.Item, error) {
	var candidates []agent.Item
	var texts []string
	size := 0
	for _, i := range in.Items[:protected(in.Items, in.KeepRecent)] {
		if i.Retain {
			continue
		}
		text := resultText(i)
		if len(text) < 512 || size+len(text) > min(24576, in.Window/2) {
			continue
		}
		candidates = append(candidates, i)
		texts = append(texts, text)
		size += len(text)
		if len(texts) == 16 {
			break
		}
	}
	if size < 8192 {
		return nil, nil
	}
	data, _ := json.Marshal(texts)
	res, err := in.LLM.Complete(ctx, llm.Request{System: prompt(ctx), Messages: []llm.Message{llm.Text("user", string(data))}, ToolChoice: llm.ToolChoice{Mode: "none"}}, nil)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var summaries []string
	if err != nil || len(res.Message.Calls()) > 0 || json.Unmarshal([]byte(res.Message.Text()), &summaries) != nil || len(summaries) != len(texts) {
		return nil, nil
	}
	var out []agent.Item
	for j, i := range candidates {
		summary := strings.TrimSpace(summaries[j])
		if summary == "" || len(summary) >= len(texts[j])/2 {
			continue
		}
		seq := i.Seq
		i.SetText(summary)
		i.Quoted = true
		i.Replaces = []int64{seq}
		out = append(out, i)
	}
	return out, nil
}
