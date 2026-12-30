package http

import (
	"net/http"
	"strings"
	"time"

	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// Task is the client projection. The scheduling tools use the domain representation.
type Task struct {
	ID               string     `json:"id"`
	SessionID        string     `json:"sessionId"`
	Title            string     `json:"title"`
	Summary          string     `json:"summary"`
	Text             string     `json:"text"`
	Due              time.Time  `json:"dueAt"`
	DeliveryDeadline *time.Time `json:"deliveryDeadlineAt,omitempty"`
	Interval         int64      `json:"intervalSeconds,omitempty"`
	MaxRuns          int64      `json:"maxRuns,omitempty"`
	ScheduledRuns    int64      `json:"scheduledRuns,omitempty"`
	Cron             string     `json:"cron,omitempty"`
	TimeZone         string     `json:"timeZone,omitempty"`
	Mode             string     `json:"mode,omitempty"`
	PublicResearch   bool       `json:"publicResearch,omitempty"`
	State            string     `json:"state"`
	RunState         string     `json:"runState,omitempty"`
	SourceMessageID  string     `json:"sourceMessageId,omitempty"`
	CreatedByWorkID  string     `json:"-"`
	ArchivedAt       *time.Time `json:"archivedAt,omitempty"`
}

func taskList(values []schedulesdata.Task) []Task {
	out := make([]Task, len(values))
	for i, v := range values {
		out[i] = Task(v)
	}
	return out
}

func (a *taskRoutes) tasks(w http.ResponseWriter, r *http.Request) {
	session := r.URL.Query().Get("sessionId")
	if !validID(w, session) {
		return
	}
	found, err := a.store.Tasks(r.Context(), session)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, taskList(found))
}

func zoneValid(value string) bool {
	if value == "" || value == "Local" {
		return value == ""
	}
	_, err := time.LoadLocation(value)
	return err == nil
}

func (a *taskRoutes) createTask(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Task
		MaxRuns *int64 `json:"maxRuns"`
	}
	if !readJSON(w, r, &input) || !validID(w, input.SessionID) {
		return
	}
	task := schedulesdata.Task(input.Task)
	if input.MaxRuns != nil {
		task.MaxRuns = *input.MaxRuns
		if task.MaxRuns < 1 {
			writeError(w, http.StatusBadRequest, "maxRuns must be positive")
			return
		}
	}
	if task.ID == "" {
		task.ID = recorderr.NewID()
	}
	if !validID(w, task.ID) {
		return
	}
	if strings.TrimSpace(task.Text) == "" || len(task.Text) > 8_000 {
		writeError(w, http.StatusBadRequest, "task text must contain between 1 and 8000 bytes")
		return
	}
	task.Cron = strings.TrimSpace(task.Cron)
	if task.Interval < 0 || task.Interval > 365*24*60*60 || task.Interval != 0 && task.Cron != "" ||
		len(task.Cron) > 128 || task.Cron == "" && task.Due.IsZero() || !zoneValid(task.TimeZone) ||
		task.State != "" || task.RunState != "" || task.SourceMessageID != "" || task.ScheduledRuns != 0 ||
		task.MaxRuns < 0 || task.MaxRuns > 0 && task.Interval == 0 && task.Cron == "" {
		writeError(w, http.StatusBadRequest, "invalid task schedule")
		return
	}
	if task.Cron != "" && len(strings.Fields(task.Cron)) != 5 {
		writeError(w, http.StatusBadRequest, "expected a five-field cron schedule")
		return
	}
	task, err := a.store.CreateTask(r.Context(), task)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, Task(task))
}

func (a *taskRoutes) cancelTask(w http.ResponseWriter, r *http.Request) {
	session, id := r.URL.Query().Get("sessionId"), r.PathValue("id")
	if !validID(w, session) || !validID(w, id) {
		return
	}
	if err := a.store.CancelTask(r.Context(), session, id); err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		OK bool `json:"ok"`
	}{true})
}
