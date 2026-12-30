package contract

import (
	"time"

	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	"github.com/dearsprout/sprout/internal/runtime/job/progress"
)

// ProgressState joins execution facts with the last observer snapshot.
// Parked work has no worker. Its durable wait always wins over the last
// observation, as does an expired or superseded lease.
type ProgressState struct {
	State, Phase, Role string
	Generation         int64
	Updated            time.Time
	Approval, Leased   bool
}

func (w ProgressState) Resolve(s progress.Snapshot) progress.Snapshot {
	kind := ""
	switch {
	case w.State != "queued" && w.State != "running":
		if s.Current.Kind != "" {
			s.Move(progress.Step{}, w.Updated)
		}
		return s
	case w.Approval:
		kind = progress.Approval
	case w.Phase == "waiting_delegation":
		kind = progress.Children
	case w.Phase == "waiting_browser":
		kind = progress.Input
	case w.Phase == "waiting_process":
		kind = progress.Process
	case w.Phase == "schedule_recovery":
		kind = progress.Retry
	case w.State == "queued":
		kind = progress.Queued
	case !w.Leased:
		kind = progress.Recovering
	case w.Generation != s.Generation || s.Current.Kind == "":
		kind = progress.Preparing
	}
	phase := s.Current.Phase
	if phase == "" && w.Role == DelegationAppBuilder {
		phase = "规划"
	}
	if kind != "" && (kind != s.Current.Kind || w.Generation != s.Generation) {
		s.Move(progress.Step{Kind: kind, Phase: phase}, w.Updated)
	}
	return s
}

// Current is the complete public activity shape. It deliberately excludes
// model names, usage, call identifiers and all model-produced text.
type Current struct {
	Kind    string    `json:"kind"`
	Label   string    `json:"label"`
	Tool    string    `json:"tool,omitempty"`
	Phase   string    `json:"phase,omitempty"`
	Started time.Time `json:"started_at"`
	Last    time.Time `json:"last_activity_at"`
}

func PublicStep(s progress.Step, d tooldata.Display) *Current {
	if s.Kind == "" {
		return nil
	}
	v := &Current{Kind: s.Kind, Tool: s.Tool, Phase: s.Phase, Started: s.Started, Last: s.Last}
	switch s.Kind {
	case progress.Queued:
		v.Label = "正在排队"
	case progress.InputReview:
		v.Label = "正在检查输入内容"
	case progress.WaitingModel:
		v.Label = "等待模型响应"
	case progress.Receiving:
		v.Label = "正在接收模型响应"
	case progress.Thinking:
		v.Label = "正在思考"
		if s.Phase == "规划" {
			v.Label = "正在思考搭建方案"
		}
	case progress.Output:
		v.Label = "正在生成内容"
	case progress.Arguments:
		v.Label = "正在准备工具参数"
		if s.Phase != "" && (d.Style == tooldata.Write || d.Style == tooldata.Edit) && d.Progress != tooldata.Generic {
			v.Label = "正在编写页面"
		}
	case progress.OutputReview:
		v.Label = "正在检查输出内容"
	case progress.Tool:
		v.Label = d.Progress
		if v.Label == "" {
			v.Label = tooldata.Generic
		}
	case progress.Approval:
		v.Label = "等待你的确认"
	case progress.Capacity:
		v.Label = "等待空闲名额"
	case progress.Retry:
		v.Label = "稍后重试"
		if s.Reason == "rate_limit" {
			v.Label = "模型繁忙，稍后重试"
		}
	case progress.Children:
		v.Label = "等待子任务完成"
	case progress.Input:
		v.Label = "等待用户接管"
	case progress.Process:
		v.Label = "等待命令完成"
	case progress.Recovering:
		v.Label = "等待恢复任务"
	default:
		v.Label = "正在准备"
	}
	// Nested observation and retry scopes inherit the builder phase.
	if s.Phase == "审查" && s.Kind != progress.Recovering && s.Kind != progress.Queued && s.Kind != progress.Preparing {
		v.Label = "正在审查应用"
	}
	return v
}
