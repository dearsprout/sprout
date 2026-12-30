package http

import (
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"

	"context"
	"net/http"
)

func (a *appRoutes) registerDynamicAppTasks(mux *http.ServeMux) {
	store, ok := a.store.(interface {
		DynamicAppTaskStatus(context.Context, string, string, string) (dynamicdata.TaskStatus, error)
	})
	if !ok {
		return
	}
	mux.HandleFunc("GET /api/v1/apps/{id}/dynamic/agent-tasks/{task}", func(w http.ResponseWriter, r *http.Request) {
		appID := r.PathValue("id")
		if !validID(w, appID) {
			return
		}
		taskID, version := r.PathValue("task"), r.URL.Query().Get("version")
		if !dynamicdata.ValidScheduleID(taskID) || !dynamicdata.ValidVersion(version) {
			writeError(w, http.StatusBadRequest, "invalid task ID or publication version")
			return
		}
		status, err := store.DynamicAppTaskStatus(r.Context(), appID, version, taskID)
		if err != nil {
			a.failDynamicApp(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, status)
	})
}
