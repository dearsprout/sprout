package http

import (
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"

	"context"
	"net/http"
	"time"
)

type dynamicAppScheduleStore interface {
	DynamicAppSchedules(context.Context, string) ([]dynamicdata.Schedule, error)
	SetDynamicAppSchedulePaused(context.Context, string, string, bool) (dynamicdata.Schedule, error)
	DeleteDynamicAppSchedule(context.Context, string, string) error
	DynamicAppScheduleRuns(context.Context, string, string, *time.Time, int) ([]dynamicdata.ScheduleRun, error)
}

func (a *appRoutes) registerDynamicAppSchedules(mux *http.ServeMux) {
	store, ok := a.store.(dynamicAppScheduleStore)
	if !ok {
		return
	}
	const route = "/api/v1/apps/{id}/dynamic/schedules"
	mux.HandleFunc("GET "+route, func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !validID(w, id) {
			return
		}
		schedules, err := store.DynamicAppSchedules(r.Context(), id)
		if err != nil {
			a.failDynamicApp(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, nonnil(schedules))
	})
	mux.HandleFunc("PATCH "+route+"/{schedule}", func(w http.ResponseWriter, r *http.Request) {
		id, scheduleID, ok := dynamicAppScheduleRoute(w, r)
		var input struct {
			Paused *bool `json:"paused"`
		}
		if !ok || !readJSON(w, r, &input) {
			return
		}
		if input.Paused == nil {
			writeError(w, http.StatusBadRequest, "paused is required")
			return
		}
		schedule, err := store.SetDynamicAppSchedulePaused(r.Context(), id, scheduleID, *input.Paused)
		if err != nil {
			a.failDynamicApp(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, schedule)
	})
	mux.HandleFunc("DELETE "+route+"/{schedule}", func(w http.ResponseWriter, r *http.Request) {
		id, scheduleID, ok := dynamicAppScheduleRoute(w, r)
		if !ok {
			return
		}
		if err := store.DeleteDynamicAppSchedule(r.Context(), id, scheduleID); err != nil {
			a.failDynamicApp(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET "+route+"/{schedule}/runs", func(w http.ResponseWriter, r *http.Request) {
		id, scheduleID, ok := dynamicAppScheduleRoute(w, r)
		if !ok {
			return
		}
		query := r.URL.Query()
		var before *time.Time
		if raw := query.Get("cursor"); raw != "" {
			before = new(time.Time)
			if !parseCursor(raw, before) || before.IsZero() {
				writeError(w, 400, "invalid_cursor")
				return
			}
		}
		limit, ok := pageLimit(query, 25, 100)
		if !ok {
			writeError(w, 400, "invalid limit")
			return
		}
		runs, err := store.DynamicAppScheduleRuns(r.Context(), id, scheduleID, before, limit+1)
		if err != nil {
			a.failDynamicApp(w, r, err)
			return
		}
		var next string
		if len(runs) > limit {
			runs = runs[:limit]
			next = pageCursor(runs[limit-1].ScheduledFor)
		}
		writeJSON(w, http.StatusOK, struct {
			Runs       []dynamicdata.ScheduleRun `json:"runs"`
			NextCursor string                    `json:"nextCursor,omitempty"`
		}{runs, next})
	})
}

func dynamicAppScheduleRoute(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	id, scheduleID := r.PathValue("id"), r.PathValue("schedule")
	if !validID(w, id) {
		return "", "", false
	}
	if !dynamicdata.ValidScheduleID(scheduleID) {
		writeError(w, http.StatusBadRequest, "invalid schedule ID")
		return "", "", false
	}
	return id, scheduleID, true
}
