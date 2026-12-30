package tools

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const AddGoalSubgoalTool = "goal.add_subgoal"

type Tools struct {
	*assistantdata.Registration
	Goals GoalStore
	Store any
}

// GoalStore defines storage needed by the goals tool handlers.
type GoalStore interface {
	Goals(context.Context, string) ([]goalsdata.Goal, error)
	Goal(context.Context, string, string) (goalsdata.Goal, error)
	CreateGoal(context.Context, string, goalsdata.Creation) (goalsdata.Goal, error)
	UpdateGoal(context.Context, string, string, goalsdata.Change) (goalsdata.Goal, error)
	GoalEntries(context.Context, string, string, *goalsdata.Cursor) ([]goalsdata.Entry, error)
	AppendGoalEntry(context.Context, string, string, string, string) (goalsdata.Entry, error)
}

func (r *Tools) RegisterGoals() {
	r.Add("goal.create", "tools/goal-create", tooldata.Use(tooldata.Change, tooldata.Shared, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "设置目标", tooldata.Generic, "setting_goal")),
		[]rttool.Field{rttool.RequiredLiteral("body"), rttool.Optional("title"), rttool.Optional("summary"), rttool.Optional("category")}, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
			metadata := goalMetadata(a)
			if metadata.Category == nil && w.GoalCategory.Valid() {
				metadata.Category = &w.GoalCategory
			}
			return r.Goals.CreateGoal(ctx, w.SessionID, goalsdata.Creation{ID: w.EffectID(), Body: a.Text("body"), Metadata: metadata})
		})
	if store, ok := r.Store.(interface {
		AddGoalSubgoal(context.Context, workdata.Work, goalsdata.Creation) (goalsdata.Goal, error)
	}); ok {
		r.Add(AddGoalSubgoalTool, "tools/goal-add-subgoal", tooldata.Use(tooldata.Change, tooldata.Root, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "使用工具 goal.add_subgoal", tooldata.Generic, tooldata.NoActivity)),
			[]rttool.Field{rttool.RequiredLiteral("body"), rttool.Optional("title"), rttool.Optional("summary"), rttool.Optional("category")}, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
				return store.AddGoalSubgoal(ctx, w.Work, goalsdata.Creation{Body: a.Text("body"), Metadata: goalMetadata(a)})
			})
	}
	if e, ok := r.Entries.Lookup(AddGoalSubgoalTool); ok {
		e.Allowed = func(w workdata.Work) bool { return w.HasGoalSubgoalIntent() }
		r.Entries.Set(e.Spec.Name, e)
	}
	r.RegisterGoalActions("goal", tooldata.Deferred, goalsdata.UserGoal, func(ctx context.Context, sessionID string) ([]goalsdata.Goal, error) {
		return r.Goals.Goals(ctx, sessionID)
	})
	r.registerTracking()
}

func (r *Tools) RegisterGoalActions(prefix string, visibility tooldata.Visibility, source goalsdata.Source, list func(context.Context, string) ([]goalsdata.Goal, error)) {
	create := r.Entries.Get(prefix + ".create")
	create.Allowed = func(w workdata.Work) bool { return !w.HasGoalSubgoalIntent() }
	r.Entries.Set(create.Spec.Name, create)
	search := func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
		return searchGoals(ctx, w, a, list)
	}
	r.Add(prefix+".list", "tools/"+prefix+"-list", tooldata.Use(tooldata.Parallel, tooldata.Shared, visibility, tooldata.Standard, map[string]tooldata.Display{"goal": tooldata.Show(tooldata.Plain, "查看目标列表", tooldata.Generic, tooldata.NoActivity), "tracking": tooldata.Show(tooldata.Plain, "使用工具 tracking.list", tooldata.Generic, tooldata.NoActivity)}[prefix]),
		[]rttool.Field{rttool.Optional("after_id")}, search)
	r.Add(prefix+".search", "tools/"+prefix+"-search", tooldata.Use(tooldata.Parallel, tooldata.Shared, visibility, tooldata.Standard, map[string]tooldata.Display{"goal": tooldata.Show(tooldata.Plain, "使用工具 goal.search", tooldata.Generic, tooldata.NoActivity), "tracking": tooldata.Show(tooldata.Plain, "使用工具 tracking.search", tooldata.Generic, tooldata.NoActivity)}[prefix]),
		[]rttool.Field{rttool.Required("query"), rttool.Optional("after_id")}, search)
	r.Add(prefix+".get", "tools/"+prefix+"-get", tooldata.Use(tooldata.Parallel, tooldata.Shared, visibility, tooldata.Standard, map[string]tooldata.Display{"goal": tooldata.Show(tooldata.Plain, "查看目标", tooldata.Generic, tooldata.NoActivity), "tracking": tooldata.Show(tooldata.Plain, "查看事项记录", tooldata.Generic, tooldata.NoActivity)}[prefix]),
		[]rttool.Field{rttool.Required("id"), rttool.Optional("before_at"), rttool.Optional("before_id"), {Name: "entries_only", Kind: "boolean"}}, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
			return r.getGoal(ctx, w, a, source)
		})
	r.Add(prefix+".create_entry", "tools/"+prefix+"-create-entry", tooldata.Use(tooldata.Change, tooldata.Shared, visibility, tooldata.Standard, map[string]tooldata.Display{"goal": tooldata.Show(tooldata.Plain, "记录目标进展", tooldata.Generic, tooldata.NoActivity), "tracking": tooldata.Show(tooldata.Plain, "记录事项进展", tooldata.Generic, tooldata.NoActivity)}[prefix]), []rttool.Field{rttool.Required("id"), rttool.RequiredLiteral("body")}, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
		if _, err := r.goalForSource(ctx, w.SessionID, a.Text("id"), source); err != nil {
			return nil, err
		}
		return r.Goals.AppendGoalEntry(ctx, w.SessionID, a.Text("id"), w.EffectID(), a.Text("body"))
	})
	revision := rttool.Field{Name: "revision", Kind: "integer"}
	fields := []rttool.Field{rttool.Required("id"), rttool.Optional("body"), rttool.Optional("title"), rttool.Optional("summary"), rttool.Optional("category"), revision}
	if source == goalsdata.AssistantTracking {
		fields = append(fields, followUpField())
	}
	r.Add(prefix+".update", "tools/"+prefix+"-update", tooldata.Use(tooldata.Change, tooldata.Shared, visibility, tooldata.Standard, map[string]tooldata.Display{"goal": tooldata.Show(tooldata.Plain, "使用工具 goal.update", tooldata.Generic, tooldata.NoActivity), "tracking": tooldata.Show(tooldata.Plain, "更新事项内容", tooldata.Generic, tooldata.NoActivity)}[prefix]),
		fields, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
			at, err := followUp(a)
			if err != nil {
				return nil, err
			}
			return r.updateGoal(ctx, w, a, source, goalsdata.Change{FollowUpAt: at, Body: goalTextArgument(a, "body"), Metadata: goalMetadata(a)})
		})
	r.Add(prefix+".set_status", "tools/"+prefix+"-set-status", tooldata.Use(tooldata.Change, tooldata.Shared, visibility, tooldata.Standard, map[string]tooldata.Display{"goal": tooldata.Show(tooldata.Plain, "使用工具 goal.set_status", tooldata.Generic, tooldata.NoActivity), "tracking": tooldata.Show(tooldata.Plain, "使用工具 tracking.set_status", tooldata.Generic, tooldata.NoActivity)}[prefix]), []rttool.Field{rttool.Required("id"), rttool.Required("status"), revision}, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
		status := strings.ToLower(strings.TrimSpace(a.Text("status")))
		if status == "done" {
			status = goalsdata.Completed
		}
		return r.updateGoal(ctx, w, a, source, goalsdata.Change{Status: &status})
	})
}

func goalTextArgument(a rttool.Arguments, name string) *string {
	if !a.Has(name) {
		return nil
	}
	value := a.Text(name)
	return &value
}

func goalMetadata(a rttool.Arguments) goalsdata.Metadata {
	metadata := goalsdata.Metadata{Title: goalTextArgument(a, "title"), Summary: goalTextArgument(a, "summary")}
	if a.Has("category") {
		category := workdata.GoalCategory(a.Text("category"))
		metadata.Category = &category
	}
	return metadata
}

type GoalDetail struct {
	*goalsdata.Goal
	Entries          []goalsdata.Entry `json:"entries"`
	EntriesTruncated bool              `json:"entriesTruncated,omitempty"`
	Next             *goalsdata.Cursor `json:"next,omitempty"`
}

func (r *Tools) goalForSource(ctx context.Context, sessionID, id string, source goalsdata.Source) (goalsdata.Goal, error) {
	goal, err := r.Goals.Goal(ctx, sessionID, id)
	if err == nil && goal.Source != source {
		return goalsdata.Goal{}, recorderr.ErrNotFound
	}
	return goal, err
}

func (r *Tools) getGoal(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments, source goalsdata.Source) (any, error) {
	id := a.Text("id")
	var cursor *goalsdata.Cursor
	if a.Text("before_at") != "" || a.Text("before_id") != "" {
		at, err := time.Parse(time.RFC3339Nano, a.Text("before_at"))
		entryID := a.Text("before_id")
		if err != nil || strings.TrimSpace(entryID) == "" || strings.ContainsRune(entryID, 0) {
			return nil, rttool.InputError("provide a valid before_at and before_id cursor")
		}
		cursor = &goalsdata.Cursor{At: at, ID: entryID}
	}
	budget := 500 << 10
	var result GoalDetail
	goal, err := r.goalForSource(ctx, w.SessionID, id, source)
	if err != nil {
		return nil, err
	}
	if !a.Boolean("entries_only") {
		size, err := json.Marshal(goal)
		if err != nil {
			return nil, err
		}
		result.Goal = &goal
		budget -= len(size)
	}
	entries, err := r.Goals.GoalEntries(ctx, w.SessionID, id, cursor)
	if err != nil {
		return nil, err
	}
	result.Entries = GoalResultPage(entries, budget)
	result.EntriesTruncated = len(result.Entries) < len(entries)
	if n := len(result.Entries); result.EntriesTruncated && n > 0 {
		last := result.Entries[n-1]
		result.Next = &goalsdata.Cursor{At: last.At, ID: last.ID}
	}
	return result, nil
}

func searchGoals(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments, listGoals func(context.Context, string) ([]goalsdata.Goal, error)) (any, error) {
	list, err := listGoals(ctx, w.SessionID)
	if err != nil {
		return nil, err
	}
	query := strings.ToLower(a.Text("query"))
	after := a.Text("after_id")
	result := make([]goalsdata.Goal, 0, min(len(list), goalsdata.PageSize+1))
	for _, goal := range list {
		if after != "" {
			if goal.ID == after {
				after = ""
			}
			continue
		}
		if strings.Contains(strings.ToLower(goal.Body), query) || strings.Contains(strings.ToLower(goal.Title), query) || strings.Contains(strings.ToLower(goal.Summary), query) {
			result = append(result, goal)
			if len(result) > goalsdata.PageSize {
				break
			}
		}
	}
	if after != "" {
		return nil, rttool.InputError("page cursor is no longer available")
	}
	page := GoalResultPage(result, 500<<10)
	response := struct {
		Goals  []goalsdata.Goal `json:"goals"`
		NextID string           `json:"nextId,omitempty"`
	}{Goals: page}
	if len(page) > 0 && len(page) < len(result) {
		response.NextID = page[len(page)-1].ID
	}
	return response, nil
}

func GoalResultPage[T any](items []T, budget int) []T {
	if len(items) == 0 {
		return []T{}
	}
	for index, item := range items[:min(len(items), goalsdata.PageSize)] {
		encoded, err := json.Marshal(item)
		if err != nil || len(encoded)+1 > budget {
			return items[:index]
		}
		budget -= len(encoded) + 1
	}
	return items[:min(len(items), goalsdata.PageSize)]
}

func (r *Tools) updateGoal(ctx context.Context, w assistantdata.Invocation, args rttool.Arguments, source goalsdata.Source, change goalsdata.Change) (goalsdata.Goal, error) {
	id := args.Text("id")
	goal, err := r.goalForSource(ctx, w.SessionID, id, source)
	if err != nil {
		return goalsdata.Goal{}, err
	}
	if args.Has("revision") {
		change.Revision = args.Integer("revision")
	} else {
		change.Revision = goal.Revision
	}
	if err := change.Validate(); err != nil {
		return goalsdata.Goal{}, rttool.InputError(err.Error())
	}
	return r.Goals.UpdateGoal(ctx, w.SessionID, id, change)
}
