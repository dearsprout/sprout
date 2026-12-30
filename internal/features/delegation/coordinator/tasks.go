package coordinator

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
	delegationdata "github.com/dearsprout/sprout/internal/features/delegation/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job/progress"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type TaskProgress struct {
	*workdata.Current
	Elapsed   int64     `json:"elapsed_ms"`
	Role      string    `json:"role,omitempty"`
	ModelCall int       `json:"model_call,omitempty"`
	Retry     int       `json:"retry"`
	Thinking  int       `json:"thinking_chars,omitempty"`
	Output    int       `json:"output_chars,omitempty"`
	LastData  time.Time `json:"last_data_at,omitzero"`
	Resume    time.Time `json:"resume_at,omitzero"`
}

type TaskStatus struct {
	Current    *TaskProgress       `json:"current,omitempty"`
	Calls      *int                `json:"model_calls,omitempty"`
	Tokens     *int                `json:"tokens,omitempty"`
	Recent     []progress.Finished `json:"recent,omitempty"`
	ID         string              `json:"id"`
	Kind       string              `json:"kind"`
	Title      string              `json:"title"`
	State      string              `json:"state"`
	CreatedAt  time.Time           `json:"createdAt"`
	UpdatedAt  time.Time           `json:"updatedAt"`
	FinishedAt *time.Time          `json:"finishedAt,omitempty"`
}

type TaskSummary struct {
	TaskStatus
	Summary string `json:"summary,omitempty"`
	Error   string `json:"error,omitempty"`
}

type TaskDetail struct {
	Timeline []progress.Finished `json:"timeline,omitempty"`
	TaskStatus
	Text   string `json:"text"`
	Result string `json:"result"`
	Error  string `json:"error,omitempty"`
}

func (c Coordinator) tasks(ctx context.Context, caller workdata.Work, id string) ([]delegationdata.TaskRecord, error) {
	store, ok := c.Store.(Lister)
	if !ok || c.Policy == nil || caller.ScopeID() == "" || caller.BackgroundSilent || caller.Scheduled {
		return nil, recorderr.ErrNotFound
	}
	q := delegationdata.TaskQuery{SessionID: caller.ScopeID(), ID: id, FinishedLimit: 10}
	if c.Policy.DirectChildren(caller) && caller.ID != "" {
		q.CoordinatorID = caller.ID
	} else if caller.Kind != workdata.KindChat || caller.DelegationContinuation || caller.OnboardingPhase != "" {
		return nil, recorderr.ErrNotFound
	}
	return store.DelegationTasks(ctx, q)
}

func (c Coordinator) List(ctx context.Context, caller workdata.Work) ([]TaskSummary, error) {
	tasks, err := c.tasks(ctx, caller, "")
	if err != nil {
		return nil, err
	}
	list := make([]TaskSummary, 0, len(tasks))
	for _, t := range tasks {
		status, summary := c.describeTask(t)
		entry := TaskSummary{TaskStatus: status}
		if Settled(t.State) {
			if strings.TrimSpace(summary) == "" && t.Error != "" {
				entry.Error = shortText(firstParagraph(t.Error))
			} else {
				entry.Summary = shortText(summary)
			}
		}
		list = append(list, entry)
	}
	return list, nil
}

func (c Coordinator) Detail(ctx context.Context, caller workdata.Work, id string) (TaskDetail, error) {
	if id == "" {
		return TaskDetail{}, recorderr.ErrNotFound
	}
	tasks, err := c.tasks(ctx, caller, id)
	if err != nil {
		return TaskDetail{}, err
	}
	if len(tasks) != 1 || tasks[0].ID != id {
		return TaskDetail{}, recorderr.ErrNotFound
	}
	t := tasks[0]
	status, _ := c.describeTask(t)
	status.Recent = nil
	if t.Progress.Calls > 0 {
		status.Calls, status.Tokens = &t.Progress.Calls, &t.Progress.Tokens
	}
	return TaskDetail{TaskStatus: status, Timeline: t.Progress.History, Text: t.Text, Result: t.Result, Error: t.Error}, nil
}

func (c Coordinator) describeTask(t delegationdata.TaskRecord) (TaskStatus, string) {
	status := TaskStatus{
		ID: t.ID, Kind: t.Role, State: t.State, Title: activitydata.Safe(t.Title, 100),
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt, FinishedAt: t.FinishedAt,
	}
	if status.Kind == "" {
		status.Kind = "subagent"
	}
	if !Settled(t.State) {
		s := t.Progress
		v := s.Current
		if v.Kind != "" {
			var d tooldata.Display
			if c.Display != nil {
				d = c.Display(v.Tool)
			}
			status.Current = &TaskProgress{Current: workdata.PublicStep(v, d), Elapsed: max(0, time.Since(v.Started).Milliseconds()), Role: v.Role, ModelCall: v.Number, Retry: v.Retry, Thinking: v.Thinking, Output: v.Output, LastData: v.LastData, Resume: v.Resume}
			status.Calls, status.Tokens = &s.Calls, &s.Tokens
			for _, item := range s.History[max(0, len(s.History)-3):] {
				status.Recent = append(status.Recent, progress.Finished{Kind: item.Kind, Tool: item.Tool, Duration: item.Duration})
			}
		}
		switch {
		case t.AwaitingApproval:
			status.State = "awaiting_approval"
		case t.Phase == "waiting_browser":
			status.State = "needs_input"
		case t.Phase == "waiting_delegation" || t.Phase == "waiting_process":
			status.State = t.Phase
		}
		return status, ""
	}
	var report struct {
		Status  string `json:"status"`
		Summary string `json:"summary"`
	}
	raw := strings.TrimSpace(t.Result)
	if (strings.HasPrefix(raw, "{") || strings.HasPrefix(raw, "[")) && json.Valid([]byte(raw)) {
		// A structured result without a summary must never degrade to raw JSON.
		_ = json.Unmarshal([]byte(raw), &report)
		switch {
		case t.Role == workdata.DelegationBrowser && (report.Status == "needs_input" || report.Status == "blocked"):
			status.State = report.Status
		case t.Role == workdata.DelegationAppBuilder && report.Status == "needs_user_input":
			status.State = "needs_input"
		}
		return status, report.Summary
	}
	return status, firstParagraph(raw)
}

func firstParagraph(s string) string {
	s = strings.TrimSpace(s)
	end := 0
	for line := range strings.Lines(s) {
		if strings.TrimSpace(line) == "" {
			break
		}
		end += len(line)
	}
	return strings.TrimSpace(s[:end])
}

func shortText(s string) string {
	const limit = 200
	runes := []rune(activitydata.Safe(strings.TrimSpace(s), limit))
	return string(runes[:min(len(runes), limit)])
}
