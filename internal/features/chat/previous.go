package chat

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func previousTurn(ctx context.Context, r *assistantdata.Role, visible []chatdata.Message) error {
	// Compare published text before the history projection adds references.
	var last string
	if r.Work.Resume == nil {
		for _, m := range slices.Backward(visible) {
			if m.Role == "assistant" && !m.BrowserCard() {
				last = m.Text
				break
			}
		}
	} else {
		for _, it := range slices.Backward(r.Work.Resume.Items) {
			if it.Role == "assistant" && it.ToolRound == 0 && !it.Quoted {
				last = it.Text()
				break
			}
		}
	}
	if last = strings.TrimSpace(last); last != "" && r.Agent.Output != nil {
		r.Agent.Output.DuplicateText = last
		r.Agent.Output.DuplicateHint = promptdata.Resolve(ctx, "chat/repeated-reply")
	}
	if r.Work.Resume != nil {
		return nil
	}
	store, ok := r.Store.(interface {
		RecentActions(context.Context, workdata.Work) ([]chatdata.RecentAction, error)
	})
	if !ok || r.Registry == nil {
		return nil
	}
	if selections, ok := r.Store.(interface {
		QuickReplyBuild(context.Context, workdata.Work) (string, error)
	}); ok {
		id, err := selections.QuickReplyBuild(ctx, r.Work)
		if err != nil {
			return err
		}
		if id != "" {
			data, _ := json.Marshal(map[string]string{"quick_reply_build_id": id})
			r.Input.Input = append([]agent.Item{agent.Text("external", string(data)).WithQuoted(true)}, r.Input.Input...)
		}
	}
	actions, err := store.RecentActions(ctx, r.Work)
	if err != nil {
		return err
	}
	data := actionSummary(actions, func(name string) bool { _, ok := r.Registry.LookupEntry(name); return ok })
	if data != "" {
		if r.Input.Thread != nil {
			r.Input.Thread.EvidenceRun = actions[0].RunID
		}
		// Keep the entire conversation prefix unchanged. Pin this turn's evidence
		// in the run once, outside the visible transcript and user authority.
		text := promptdata.Resolve(ctx, "chat/recent-actions") + "\n最近一轮工具记录\n" + data
		item := agent.Text("system", text).WithTrustedInstruction(true)
		r.Input.Input = append([]agent.Item{item}, r.Input.Input...)
	}
	return nil
}

func actionSummary(actions []chatdata.RecentAction, known func(string) bool) string {
	var lines []string
	remaining := 2048 - 2
	for _, a := range actions {
		if len(lines) == 12 {
			break
		}
		if len(a.Tool) > 80 || !known(a.Tool) {
			continue
		}
		switch toolresult.Outcome(a.Status) {
		case toolresult.ToolCompleted, toolresult.ToolFailed, toolresult.ToolUnknown, toolresult.ToolNotDispatched:
		default:
			continue
		}
		if len(a.ID) != 32 {
			a.ID = ""
		} else if _, err := hex.DecodeString(a.ID); err != nil {
			a.ID = ""
		}
		raw, _ := json.Marshal(a)
		if len(raw)+1 > remaining {
			break
		}
		remaining -= len(raw) + 1
		lines = append(lines, string(raw))
	}
	if len(lines) == 0 {
		return ""
	}
	slices.Reverse(lines)
	return "[" + strings.Join(lines, ",") + "]"
}
