package tools

import (
	"context"
	"strings"
	"time"

	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type Tools struct {
	*assistantdata.Registration
	PublicReader func(context.Context, string) (publicwebcontract.Page, error)
	Store        any
	Tasks        TaskStore
}

// TaskStore defines storage needed by the tasks tool handlers.
type TaskStore interface {
	CreateTask(context.Context, schedulesdata.Task) (schedulesdata.Task, error)
	Tasks(context.Context, string) ([]schedulesdata.Task, error)
	UpdateTask(context.Context, schedulesdata.Task) (schedulesdata.Task, error)
	RunTask(context.Context, string, string, string) error
	CancelTask(context.Context, string, string) error
}

func (r *Tools) RegisterTasks() {
	schedule := []rttool.Field{rttool.Optional("at"), {Name: "delay_seconds", Kind: "integer"}, {Name: "interval_seconds", Kind: "integer"}, rttool.Optional("expression"), rttool.Optional("zone")}
	add := append([]rttool.Field{rttool.Required("title"), rttool.RequiredLiteral("summary"), rttool.RequiredLiteral("body"), rttool.Optional("mode"), {Name: "max_runs", Kind: "integer"}, rttool.Optional("delivery_deadline")}, schedule...)
	promptID := "tools/cron-create"
	if r.PublicReader != nil {
		add = append(add, rttool.Field{Name: "public_research", Kind: "boolean"})
		promptID = "schedules/cron-create-public"
	}
	edit := append([]rttool.Field{rttool.Required("id"), rttool.Optional("title"), rttool.Optional("summary"), rttool.Optional("body"), rttool.Optional("delivery_deadline")}, schedule...)
	r.Add("cron.create", promptID, tooldata.Use(tooldata.Change, tooldata.Shared, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "创建定时任务", tooldata.Generic, tooldata.NoActivity)), add, func(ctx context.Context, work assistantdata.Invocation, a rttool.Arguments) (any, error) {
		task := schedulesdata.Task{ID: work.EffectID(), SessionID: work.SessionID, Title: a.Text("title"), Summary: a.Text("summary"), Text: a.Text("body"), Mode: a.Text("mode"),
			CreatedByWorkID: work.ID, PublicResearch: a.Boolean("public_research")}
		if err := task.NormalizeDisplay(); err != nil {
			return nil, rttool.InputError(err.Error())
		}
		if err := applySchedule(&task, a, time.Now()); err != nil {
			return nil, err
		}
		if a.Has("max_runs") {
			task.MaxRuns = a.Integer("max_runs")
			if task.MaxRuns < 1 || task.Interval == 0 && task.Cron == "" {
				return nil, rttool.InputError("max_runs requires a positive count and a repeating schedule")
			}
		}
		if strings.TrimSpace(task.Text) == "" || task.Due.IsZero() && task.Cron == "" {
			return nil, rttool.InputError("provide task text and a schedule")
		}
		return r.Tasks.CreateTask(ctx, task)
	})
	r.Add("cron.list", "tools/cron-list", tooldata.Use(tooldata.Serial, tooldata.Shared, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "查看定时任务", tooldata.Generic, tooldata.NoActivity)), nil, func(ctx context.Context, work assistantdata.Invocation, _ rttool.Arguments) (any, error) {
		tasks, err := r.Tasks.Tasks(ctx, work.SessionID)
		active := make([]schedulesdata.Task, 0, len(tasks))
		for _, task := range tasks {
			switch task.State {
			case "scheduled", "paused", "pending_delivery", "queued", "running":
				active = append(active, task)
			}
		}
		return active, err
	})
	r.Add("cron.get", "tools/cron-get", tooldata.Use(tooldata.Serial, tooldata.Shared, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "核对定时任务", tooldata.Generic, tooldata.NoActivity)), []rttool.Field{rttool.Required("id")}, func(ctx context.Context, work assistantdata.Invocation, a rttool.Arguments) (any, error) {
		return r.findTask(ctx, work.SessionID, a.Text("id"))
	})
	r.Add("cron.update", "tools/cron-update", tooldata.Use(tooldata.Change, tooldata.Shared, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "使用工具 cron.update", tooldata.Generic, tooldata.NoActivity)), edit, func(ctx context.Context, work assistantdata.Invocation, a rttool.Arguments) (any, error) {
		if len(a) == 1 {
			return nil, rttool.InputError("provide a field to change")
		}
		task, err := r.findTask(ctx, work.SessionID, a.Text("id"))
		if err != nil {
			return nil, err
		}
		if task.State != "scheduled" && task.State != "paused" {
			return nil, rttool.InputError("task is no longer scheduled")
		}
		if a.Has("title") {
			task.Title = a.Text("title")
		}
		if a.Has("summary") {
			task.Summary = a.Text("summary")
		}
		if a.Has("body") {
			if !a.Has("title") || !a.Has("summary") {
				return nil, rttool.InputError("changing body requires both title and summary")
			}
			task.Text = a.Text("body")
			if strings.TrimSpace(task.Text) == "" {
				return nil, rttool.InputError("task text is required")
			}
		}
		if err := task.NormalizeDisplay(); err != nil {
			return nil, rttool.InputError(err.Error())
		}
		if err := applySchedule(&task, a, time.Now()); err != nil {
			return nil, err
		}
		return r.Tasks.UpdateTask(ctx, task)
	})
	r.Add("cron.delete", "tools/cron-delete", tooldata.Use(tooldata.Change, tooldata.Shared, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "使用工具 cron.delete", tooldata.Generic, tooldata.NoActivity)), []rttool.Field{rttool.Required("id")}, func(ctx context.Context, work assistantdata.Invocation, a rttool.Arguments) (any, error) {
		id := a.Text("id")
		err := r.Tasks.CancelTask(ctx, work.SessionID, id)
		return map[string]any{"id": id, "state": "cancelled"}, err
	})
	r.Add("cron.run", "tools/cron-run", tooldata.Use(tooldata.Change, tooldata.Shared, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "使用工具 cron.run", tooldata.Generic, tooldata.NoActivity)), []rttool.Field{rttool.Required("id")}, func(ctx context.Context, work assistantdata.Invocation, a rttool.Arguments) (any, error) {
		err := r.Tasks.RunTask(ctx, work.SessionID, a.Text("id"), work.EffectID())
		return map[string]bool{"queued": err == nil}, err
	})
	if store, ok := r.Store.(interface {
		SetTaskPaused(context.Context, string, string, bool) (schedulesdata.Task, error)
	}); ok {
		r.Add("cron.pause", "tools/cron-pause", tooldata.Use(tooldata.Change, tooldata.Shared, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "使用工具 cron.pause", tooldata.Generic, tooldata.NoActivity)),
			[]rttool.Field{rttool.Required("id")}, func(ctx context.Context, work assistantdata.Invocation, a rttool.Arguments) (any, error) {
				return store.SetTaskPaused(ctx, work.SessionID, a.Text("id"), true)
			})
		r.Add("cron.resume", "tools/cron-resume", tooldata.Use(tooldata.Change, tooldata.Shared, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "使用工具 cron.resume", tooldata.Generic, tooldata.NoActivity)),
			[]rttool.Field{rttool.Required("id")}, func(ctx context.Context, work assistantdata.Invocation, a rttool.Arguments) (any, error) {
				return store.SetTaskPaused(ctx, work.SessionID, a.Text("id"), false)
			})
	}
}

func (r *Tools) findTask(ctx context.Context, session, id string) (schedulesdata.Task, error) {
	tasks, err := r.Tasks.Tasks(ctx, session)
	if err != nil {
		return schedulesdata.Task{}, err
	}
	for _, task := range tasks {
		if task.ID == id {
			return task, nil
		}
	}
	return schedulesdata.Task{}, recorderr.ErrNotFound
}

func applySchedule(task *schedulesdata.Task, a rttool.Arguments, now time.Time) error {
	at, delay := a.Has("at"), a.Has("delay_seconds")
	calendar := a.Has("expression") || a.Has("zone")
	if at && delay || calendar && (at || delay || a.Has("interval_seconds")) {
		return rttool.InputError("provide one schedule type")
	}
	if calendar {
		expr, zone := a.Text("expression"), a.Text("zone")
		if zone == "" || len(strings.Fields(expr)) != 5 {
			return rttool.InputError("provide a five-field cron expression and an IANA zone")
		}
		if _, err := time.LoadLocation(zone); err != nil {
			return rttool.InputError("invalid time zone")
		}
		task.Cron, task.TimeZone, task.Interval, task.Due = expr, zone, 0, time.Time{}
	}
	if at {
		due, err := time.Parse(time.RFC3339, a.Text("at"))
		if err != nil || !due.After(now) {
			return rttool.InputError("provide a future RFC3339 date with a time zone")
		}
		task.Due = due
	}
	if delay {
		seconds := a.Integer("delay_seconds")
		if seconds < 1 || seconds > 315576000 {
			return rttool.InputError("delay_seconds is out of range")
		}
		task.Due = now.Add(time.Duration(seconds) * time.Second)
	}
	if a.Has("interval_seconds") {
		interval := a.Integer("interval_seconds")
		if interval < 0 || interval > 365*24*60*60 {
			return rttool.InputError("interval_seconds is out of range")
		}
		task.Interval = interval
	}
	if at || delay || a.Has("interval_seconds") {
		task.Cron, task.TimeZone = "", ""
	}
	if a.Has("delivery_deadline") {
		task.DeliveryDeadline = nil
		if value := a.Text("delivery_deadline"); value != "" {
			deadline, err := time.Parse(time.RFC3339, value)
			if err != nil {
				return rttool.InputError("delivery_deadline requires an RFC3339 time with a time zone")
			}
			task.DeliveryDeadline = &deadline
		}
	}
	return nil
}
