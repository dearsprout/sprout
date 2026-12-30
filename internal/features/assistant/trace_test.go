package assistant

import (
	"context"
	"encoding/json"
	"fmt"

	browserreportdata "github.com/dearsprout/sprout/internal/features/browser/report/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/delegation/roles"
	"github.com/dearsprout/sprout/internal/features/feed"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	skillcontext "github.com/dearsprout/sprout/internal/features/skills"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	retry "github.com/dearsprout/sprout/internal/runtime/agent/retry"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func invokeAuthorized(r assistantdata.Host, ctx context.Context, w workdata.Work, c tool.Call, a permissions.Action) assistantdata.Result {
	h := r.Handler(c.Name, w, &a, func(context.Context, map[string]string) error { return nil }, func([]agent.Item) map[string]string { return nil })
	v, e := h(ctx, tool.Action{Call: c})
	if e != nil {
		panic(e)
	}
	return assistantdata.Result{Content: v.Text, Images: v.Images, Outcome: toolresult.Outcome(v.Status)}
}
func invoke(r assistantdata.Host, ctx context.Context, w workdata.Work, c tool.Call) string {
	return invokeAuthorized(r, ctx, w, c, permissions.Action{}).Content
}

// runFixture is test input for seeding the append-only log, never stored by the service.
type runFixture struct {
	Version                                          int
	System                                           string
	Messages                                         []agent.Item
	Pending                                          []tool.Call
	Rounds                                           int
	Final                                            string
	ToolInFlight                                     string
	ToolEffect                                       *bool
	Effects, Uncertain                               []string
	WorkInputSeq, ProcessResultSeq                   int64
	Finalizing, Join                                 bool
	BrowserReport                                    *browserreportdata.Report
	QuickReplies                                     []chatdata.QuickReplyOption
	LoadedNamespaces                                 []string
	Feed                                             json.RawMessage
	Active, Visible                                  bool
	Recovery                                         retry.RetryState
	DiscoverySteps, FinalAttempts                    int
	ProcessInstructions, ProcessRecoveryInstructions bool
	SkillUses                                        map[string]string
	SummaryDone                                      bool
	Rejection, Candidate, Report                     string
	Repairs, Extension                               int
	DelegationDecision                               roles.Decision
}

func (c *runFixture) BeginTool(id string, effect bool) { c.ToolInFlight = id; c.ToolEffect = &effect }
func (c *runFixture) ClearTool()                       { c.ToolInFlight = ""; c.ToolEffect = nil }
func (c runFixture) view() *workdata.Resume {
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
	if len(c.SkillUses) > 0 && len(skillcontext.SkillUses(items)) == 0 {
		for id, version := range c.SkillUses {
			arg, _ := json.Marshal(map[string]string{"id": id})
			body, _ := json.Marshal(map[string]string{"version": version, "body": "test"})
			items = append([]agent.Item{agent.Assistant("", tool.Call{ToolCall: llm.ToolCall{Name: "skill.read", ID: "seedSkill", Arguments: string(arg)}}), agent.ToolResult("seedSkill", 0, toolresult.ToolCompleted, string(body)).WithTrustedInstruction(true)}, items...)
		}
	}
	if c.DelegationDecision != "" && c.DelegationDecision != "pending" || c.BrowserReport != nil && len(items) > 0 && len(items[len(items)-1].Structured) > 0 {
		cp.Completed = true
		cp.FinalSeq = int64(len(items))
	} else if c.Final != "" {
		if len(items) == 0 || items[len(items)-1].Role != "assistant" || items[len(items)-1].Text() != c.Final {
			items = append(items, agent.Assistant(c.Final))
		}
		cp.Completed = true
		cp.FinalSeq = int64(len(items))
	}
	if n := len(items); n > 0 {
		if c.BrowserReport != nil && items[n-1].Role == "user" {
			items = append(items, agent.Assistant("report"))
			n++
		}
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
func project(cp agent.Checkpoint, items []agent.Item) runFixture {
	f := runFixture{Version: 1, Messages: items, Rounds: cp.Steps, Finalizing: cp.Finalizing, DiscoverySteps: cp.DiscoverySteps, FinalAttempts: cp.FinalAttempts, WorkInputSeq: cp.Offsets["1"], ProcessResultSeq: cp.Offsets["2"], Active: cp.Inference.Active, Visible: cp.Inference.Visible, Recovery: cp.Inference.Recovery}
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
func readTrace(v *workdata.Resume) (runFixture, error) {
	if v == nil {
		return runFixture{}, fmt.Errorf("missing run")
	}
	c := project(v.Cursor, v.Items)
	if d, e := feed.DeskFor(v); e == nil {
		c.Feed = d.Generation
		c.Final = d.Publication
	}
	return c, nil
}
