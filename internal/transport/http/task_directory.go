package http

import (
	"context"
	"net/http"

	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
)

type taskDirectoryStore interface {
	taskDetailStore
	TaskDirectorySnapshot(context.Context) (schedulesdata.TaskDirectorySnapshot, error)
	TaskDirectoryEvents(context.Context, int64) ([]schedulesdata.TaskDirectoryEvent, int64, error)
}

func (a *taskRoutes) registerTaskDirectory(mux *http.ServeMux) {
	store, ok := a.store.(taskDirectoryStore)
	if !ok {
		return
	}
	register := func(segment string, handler http.HandlerFunc) {
		mux.HandleFunc("GET /api/v1/tasks/"+segment, func(w http.ResponseWriter, r *http.Request) {
			// Existing custom task IDs can have the same spelling as these
			// collection resources. Their detail requests carry sessionId.
			if r.URL.Query().Has("sessionId") {
				r.SetPathValue("id", segment)
				a.getTaskDetail(store, w, r)
				return
			}
			handler(w, r)
		})
	}
	register("directory", func(w http.ResponseWriter, r *http.Request) {
		snapshot, err := store.TaskDirectorySnapshot(r.Context())
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			Revision int64  `json:"revision"`
			Tasks    []Task `json:"tasks"`
		}{snapshot.Revision, taskList(snapshot.Tasks)})
	})
	register("events", func(w http.ResponseWriter, r *http.Request) {
		// Remember unrelated events scanned on this connection. Keep the
		// public reconnect cursor tied to the last emitted task sequence.
		var scannedThrough int64
		read := func(ctx context.Context, after int64) ([]schedulesdata.TaskDirectoryEvent, error) {
			events, through, err := store.TaskDirectoryEvents(ctx, max(after, scannedThrough))
			if err == nil {
				scannedThrough = through
			}
			return events, err
		}
		streamEvents(a.httpCore, w, r, "task.updated", nil, read, func(event schedulesdata.TaskDirectoryEvent) int64 { return event.Seq })
	})
}
