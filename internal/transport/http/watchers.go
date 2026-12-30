package http

import (
	"context"
	"net/http"
	"strconv"

	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

type watcherPort interface {
	data.WatcherStore
	WatcherEvents(context.Context, int64) ([]data.WatcherEvent, error)
}

func (a *taskRoutes) registerWatchers(mux *http.ServeMux) {
	store, ok := a.store.(watcherPort)
	if !ok {
		return
	}
	mux.HandleFunc("GET /api/v1/watchers", func(w http.ResponseWriter, r *http.Request) {
		list, revision, err := store.Watchers(r.Context(), "")
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			Revision int64          `json:"revision"`
			Watchers []data.Watcher `json:"watchers"`
		}{revision, nonnil(list)})
	})
	mux.HandleFunc("GET /api/v1/watchers/events", func(w http.ResponseWriter, r *http.Request) {
		streamEvents(a.httpCore, w, r, "watcher.updated", nil, store.WatcherEvents, func(e data.WatcherEvent) int64 { return e.Seq })
	})
	mux.HandleFunc("GET /api/v1/watchers/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !validID(w, id) {
			return
		}
		item, err := store.Watcher(r.Context(), "", id)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		runs, err := store.WatcherRuns(r.Context(), item.SessionID, id)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			data.Watcher
			Runs []data.WatcherRun `json:"runs"`
		}{item, nonnil(runs)})
	})
	mux.HandleFunc("PATCH /api/v1/watchers/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var input struct {
			Enabled  *bool  `json:"isEnabled"`
			Revision *int64 `json:"revision,omitempty"`
		}
		if !validID(w, id) || !readJSON(w, r, &input) {
			return
		}
		if input.Enabled == nil || input.Revision != nil && *input.Revision <= 0 {
			writeError(w, http.StatusBadRequest, "invalid watcher settings")
			return
		}
		item, err := store.Watcher(r.Context(), "", id)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		if item.Trigger == "script" && *input.Enabled && !a.execAvailable {
			writeError(w, http.StatusServiceUnavailable, "unavailable")
			return
		}
		revision := item.Revision
		if input.Revision != nil {
			revision = *input.Revision
		}
		if err := store.SetWatcherEnabled(r.Context(), item.SessionID, id, revision, *input.Enabled); err != nil {
			a.fail(w, r, err)
			return
		}
		updated, err := store.Watcher(r.Context(), item.SessionID, id)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, updated)
	})
	mux.HandleFunc("DELETE /api/v1/watchers/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !validID(w, id) {
			return
		}
		var revision int64
		if value := r.URL.Query().Get("revision"); value != "" {
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil || n < 1 {
				writeError(w, http.StatusBadRequest, "invalid revision")
				return
			}
			revision = n
		}
		if err := store.DeleteWatcher(r.Context(), "", id, revision); err != nil {
			a.fail(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
