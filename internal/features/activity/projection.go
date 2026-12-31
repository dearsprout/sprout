package activity

import (
	"fmt"
	"sort"
	"strings"
	"time"

	data "github.com/dearsprout/sprout/internal/features/activity/contract"
	browser "github.com/dearsprout/sprout/internal/features/browser/report/contract"
	"github.com/dearsprout/sprout/internal/runtime/job/progress"
)

func before(a, b string) bool {
	x, _ := time.Parse(time.RFC3339Nano, a)
	y, _ := time.Parse(time.RFC3339Nano, b)
	return x.Before(y)
}

func newStep(id string, w data.Work, sec data.Section, at, status, title, subtitle, report string) data.Step {
	return data.Step{WorkID: w.ID, Report: report, Action: data.Action{
		ID: id, AgentID: w.Agent, Icon: "task_running", Title: title, Subtitle: subtitle, Status: status,
		CreatedAt: at, SectionKey: sec.Key, SectionTitle: sec.Title, SectionOrder: sec.Order,
	}}
}

func workResult(w data.Work) string {
	raw := first(w.Error, w.Result)
	if report, err := browser.Parse(w.Result); err == nil {
		raw = report.Summary
	}
	if v, ok := data.RedactedJSON(raw); ok {
		switch v.(type) {
		case fields, []any, string:
			raw = resultText(0, raw, v, true)
		}
	}
	return Clean(raw, 600)
}

func childEnd(w data.Work, sec data.Section) data.Step {
	title, status, result := "子任务成功", "success", workResult(w)
	switch {
	case w.AwaitingInput:
		title, status = "等待用户接管", "running"
	case w.State == "cancelled":
		title, status, result = "子任务已停止", "failed", "已停止尚未完成的工作"
	case w.State != "completed":
		title, status = "子任务失败", "failed"
		if report, err := browser.Parse(w.Result); err == nil && report.Status == browser.NeedsInput {
			title, status = "已请求用户接管", "success"
		}
	}
	result = first(result, "没有可确认的结果说明")
	step := newStep("end:"+w.ID, w, sec, w.Updated, status, title, short(sentences(result, 1), 80), result)
	step.Summarize = status != "running" && longDetail(result)
	return step
}

// Project builds the user-visible facts. Continuations belong to the main
// executor. Children are numbered by admission time, independent of depth.
func Project(s data.Snapshot) data.Projection {
	root := s.Works[0]
	ordered := append([]data.Work(nil), s.Works[1:]...)
	sort.SliceStable(ordered, func(i, j int) bool { return before(ordered[i].Created, ordered[j].Created) })
	final := root
	waiting, active := false, false
	latest := root.Updated
	works := make(map[string]data.Work)
	for _, w := range s.Works {
		works[w.ID] = w
		if w.Kind == "continuation" && !before(w.Created, final.Created) {
			final = w
		}
		waiting = waiting || w.AwaitingInput
		active = active || w.Active()
		if before(latest, w.Updated) {
			latest = w.Updated
		}
	}
	main := data.Section{Key: root.ID, Title: "主任务", Status: final.State, Current: final.Current}
	view := data.Projection{Sections: []data.Section{main}, Request: line(root.Text, 200)}
	sections := map[string]data.Section{root.ID: main}
	children := map[string]string{}
	resumed := map[string]bool{}
	instructions := map[string]string{}
	finishedChildren := 0
	for _, w := range ordered {
		if w.Kind == "continuation" {
			sections[w.ID] = main
			continue
		}
		name := first(line(w.DelegationTitle, 100), line(w.Text, 40), "协作任务")
		n := len(view.Sections)
		sec := data.Section{Key: w.ID, Title: fmt.Sprintf("子任务 %02d · %s", n, name), Order: n, Status: w.State, Current: w.Current}
		if w.AwaitingInput {
			sec.Status = "running"
		}
		sections[w.ID] = sec
		children[w.ID] = name
		view.Sections = append(view.Sections, sec)
		start, receipt := "子任务开始", "已接收任务："
		if w.ResumedTaskID != "" {
			resumed[w.ResumedTaskID] = true
			start, receipt = "子任务继续", "已恢复原任务："
		}
		view.Steps = append(view.Steps, newStep("start:"+w.ID, w, sec, w.Created, "success", start, name, receipt+name))
	}
	for _, t := range s.Tools {
		step, child := toolStep(t, works[t.WorkID], sections[t.WorkID])
		// A successful spawn is represented by the admission marker below.
		if _, ok := children[child]; ok || resumed[child] {
			instructions[child] = step.Report
			continue
		}
		view.Steps = append(view.Steps, step)
	}
	for _, w := range ordered {
		name, ok := children[w.ID]
		if !ok {
			continue
		}
		dispatch := "派出子任务："
		if w.ResumedTaskID != "" {
			dispatch = "恢复原任务："
		}
		key := first(w.ResumedTaskID, w.ID)
		detail := first(instructions[key], taskText(w.Text), "已"+dispatch+name)
		view.Steps = append(view.Steps, newStep("dispatch:"+w.ID, root, main, w.Created, "success", dispatch+name, "已受理", detail))
		if !w.Active() {
			finishedChildren++
			view.Steps = append(view.Steps, childEnd(w, sections[w.ID]))
		}
	}
	sort.SliceStable(view.Steps, func(i, j int) bool { return before(view.Steps[i].CreatedAt, view.Steps[j].CreatedAt) })
	th := data.Thread{ID: root.ID, Icon: "task_running", CreatedAt: root.Created, Status: "running"}
	var subject, latestTitle string
	var commandSubject bool
	for _, step := range view.Steps {
		if step.SectionOrder == 0 && subject == "" && !strings.HasPrefix(step.Title, "加载工具 ") {
			subject, commandSubject = step.Title, step.IsCommand
		}
		latestTitle = step.Title
		// Receipts can reach the projection before an executor starts, or
		// without a dispatch (for example a rejected call). A newer receipt
		// supersedes idle preparation, never a running scope or a later step.
		sec := &view.Sections[step.SectionOrder]
		if v := sec.Current; v != nil && v.Kind == progress.Preparing {
			if at, err := time.Parse(time.RFC3339Nano, step.CreatedAt); err == nil && !at.Before(v.Started) {
				receipt := *v
				receipt.Label, receipt.Last = step.Title, at
				sec.Current = &receipt
			}
		}
	}
	th.Name = first(short(view.Request, 42), subject, latestTitle, "助理任务")
	if commandSubject {
		th.Name = subject
	}
	th.StatusTitle = first(latestTitle, "正在准备")
	th.Subtitle = fmt.Sprintf("共 %d 步", len(view.Steps))
	if waiting && !root.StopRequested {
		th.StatusTitle = "等待用户接管"
	} else if !active {
		th.Status, th.FinishedAt = "completed", latest
		view.Result = workResult(final)
		switch {
		case root.StopRequested || final.State == "cancelled":
			th.FinishStatus, th.StatusTitle = "cancelled", "已停止"
			view.Result = "已停止尚未结束的工作，已确认的结果仍保留。未确认的外部操作结果请查看相应步骤。"
		case final.State == "failed":
			th.FinishStatus, th.StatusTitle = "failed", "执行失败"
		default:
			th.FinishStatus, th.StatusTitle = "success", "已完成"
		}
		th.FinishMessage = first(Summary(view.Result), th.StatusTitle)
		th.Subtitle = fmt.Sprintf("%s · %d 步", th.StatusTitle, len(view.Steps))
	}
	th.Follow(view.Sections)
	view.Thread = th
	view.Phase = fmt.Sprintf("%s:%t:%d:%d:%d:%s", th.Status, waiting, len(children), finishedChildren, len(s.Tools)/data.BatchSize, final.ID)
	return view
}
