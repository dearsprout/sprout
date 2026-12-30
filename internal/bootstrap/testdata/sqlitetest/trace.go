package sqlitetest

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	browserreportdata "github.com/dearsprout/sprout/internal/features/browser/report/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/feed"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	retry "github.com/dearsprout/sprout/internal/runtime/agent/retry"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func InvokeAuthorized(r *toolspkg.Registry, ctx context.Context, w workdata.Work, c tool.Call, a permissions.Action) assistantdata.Result {
	h := r.Handler(c.Name, w, &a, func(context.Context, map[string]string) error { return nil }, func([]agent.Item) map[string]string { return nil })
	v, e := h(ctx, tool.Action{Call: c})
	if e != nil {
		panic(e)
	}
	return assistantdata.Result{Content: v.Text, Images: v.Images, Outcome: toolresult.Outcome(v.Status)}
}

func Invoke(r *toolspkg.Registry, ctx context.Context, w workdata.Work, c tool.Call) string {
	return InvokeAuthorized(r, ctx, w, c, permissions.Action{}).Content
}

// runFixture is test input for seeding the append-only log, never stored by the service.
type RunFixture struct {
	Version                        int
	System                         string
	Messages                       []agent.Item
	Pending                        []tool.Call
	Rounds                         int
	Final                          string
	ToolInFlight                   string
	ToolEffect                     *bool
	Effects, Uncertain             []string
	WorkInputSeq, ProcessResultSeq int64
	Finalizing, Join               bool
	BrowserReport                  *browserreportdata.Report
	QuickReplies                   []chatdata.QuickReplyOption
	LoadedNamespaces               []string
	Feed                           json.RawMessage
	Active, Visible                bool
	Recovery                       retry.RetryState
	DiscoverySteps, FinalAttempts  int
}

func (c *RunFixture) BeginTool(id string, effect bool) { c.ToolInFlight = id; c.ToolEffect = &effect }

func (c *RunFixture) ClearTool() { c.ToolInFlight = ""; c.ToolEffect = nil }

func (c RunFixture) view() *workdata.Resume {
	cp := agent.Checkpoint{Version: 1, Steps: c.Rounds, DiscoverySteps: c.DiscoverySteps, Finalizing: c.Finalizing, FinalAttempts: c.FinalAttempts, Inference: agent.InferenceState{Active: c.Active, Visible: c.Visible, Recovery: c.Recovery}, Offsets: map[string]int64{"1": c.WorkInputSeq, "2": c.ProcessResultSeq}}
	for _, p := range c.Pending {
		cp.Pending = append(cp.Pending, p.ToolCall)
		cp.PendingStep = p.Step
		if cp.PendingStep == 0 {
			cp.PendingStep = cp.Steps
		}
	}
	if c.ToolInFlight != "" {
		cp.InFlight = &agent.InFlightCall{ID: c.ToolInFlight, Annotations: tool.Annotations{Destructive: c.ToolEffect == nil || *c.ToolEffect, ReadOnly: c.ToolEffect != nil && !*c.ToolEffect}}
	}
	items := append([]agent.Item{}, c.Messages...)
	if len(c.QuickReplies) > 0 {
		call := tool.Call{ToolCall: llm.ToolCall{ID: "options", Name: chatdata.OfferQuickReplies, Arguments: "{}"}, Step: 1}
		body, _ := json.Marshal(chatdata.QuickReplies{Options: c.QuickReplies})
		items = append(items, agent.Assistant("", call), agent.ToolResult(call.ID, call.Step, toolresult.ToolCompleted, string(body)))
	}
	if c.Join {
		c.Final = "waiting"
	}
	if c.BrowserReport != nil {
		b, _ := json.Marshal(c.BrowserReport)
		c.Final = string(b)
	}
	if c.Final != "" {
		if len(items) == 0 || items[len(items)-1].Role != "assistant" || items[len(items)-1].Text() != c.Final {
			items = append(items, agent.Assistant(c.Final))
		}
		cp.Completed = true
		cp.FinalSeq = int64(len(items))
	}
	if n := len(items); n > 0 {
		if c.BrowserReport != nil {
			items[n-1].Structured, _ = json.Marshal(c.BrowserReport)
		}
		for i := range c.Effects {
			if i < n {
				items[n-i-1].Effect = c.Effects[len(c.Effects)-1-i]
			}
		}
	}
	for i := range items {
		items[i].Seq = int64(i + 1)
		if items[i].ID == "" {
			items[i].ID = fmt.Sprintf("seed-%d", i)
		}
	}
	cp.ItemSeq = int64(len(items))
	v := &workdata.Resume{Items: items, Cursor: cp, Records: map[string]json.RawMessage{}}
	if c.Join {
		v.Records["join"] = json.RawMessage("true")
	}
	return v
}

func project(cp agent.Checkpoint, items []agent.Item) RunFixture {
	f := RunFixture{Version: 1, Messages: items, Rounds: cp.Steps, Finalizing: cp.Finalizing, DiscoverySteps: cp.DiscoverySteps, FinalAttempts: cp.FinalAttempts, WorkInputSeq: cp.Offsets["1"], ProcessResultSeq: cp.Offsets["2"], Active: cp.Inference.Active, Visible: cp.Inference.Visible, Recovery: cp.Inference.Recovery}
	for _, p := range cp.Pending {
		f.Pending = append(f.Pending, tool.Call{ToolCall: p, Step: cp.PendingStep})
	}
	if cp.InFlight != nil {
		f.BeginTool(cp.InFlight.ID, cp.InFlight.Annotations.Destructive)
	}
	f.Effects, f.Uncertain = agent.Effects(items)
	if cp.Completed {
		for _, it := range items {
			if it.Seq == cp.FinalSeq {
				f.Final = it.Text()
			}
		}
	}
	f.BrowserReport, _ = browserreportdata.FromLog(items)
	return f
}

func ReadTrace(v *workdata.Resume) (RunFixture, error) {
	if v == nil {
		return RunFixture{}, fmt.Errorf("missing run")
	}
	c := project(v.Cursor, v.Items)
	if d, e := feed.DeskFor(v); e == nil {
		c.Feed = d.Generation
		c.Final = d.Publication
	}
	return c, nil
}

func RecordTrace(s *sqlite.Store, ctx context.Context, w workdata.Work, c RunFixture) error {
	v := c.view()
	if w.Kind == "feed" && len(c.Messages) > 0 {
		return s.SaveDesk(ctx, w, feeddata.Desk{Plan: json.RawMessage(c.Messages[0].Text()), Generation: c.Feed, Publication: c.Final})
	}
	prev, old, _, err := s.Load(ctx, w.ID)
	if err != nil {
		return err
	}
	batch := []agent.Item{}
	for i, it := range v.Items {
		if i < len(old) && old[i].Text() == it.Text() && old[i].Role == it.Role && fmt.Sprint(old[i].Calls()) == fmt.Sprint(it.Calls()) {
			continue
		}
		if i < len(old) {
			if it.Role != "tool" {
				it.Replaces = []int64{old[i].Seq}
			}
		}
		it.Seq = prev.ItemSeq + int64(len(batch)) + 1
		it.ID = fmt.Sprintf("%s/%d", w.ID, it.Seq)
		batch = append(batch, it)
	}
	v.Cursor.ItemSeq = prev.ItemSeq + int64(len(batch))
	if v.Cursor.Completed {
		v.Cursor.FinalSeq = v.Cursor.ItemSeq
	}
	return s.Commit(ctx, job.Lease{JobID: w.ID, Owner: w.Owner, Generation: w.Generation}, w.ID, batch, v.Cursor)
}
