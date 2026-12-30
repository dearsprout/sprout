package http

import (
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"

	"context"
	"net/http"
)

type ownerGoalStore interface {
	OwnerGoalSnapshot(context.Context) (goalsdata.OwnerSnapshot, error)
	OwnerGoalEvents(context.Context, int64) ([]goalsdata.OwnerEvent, error)
}

func (a *goalRoutes) registerOwnerGoals(mux *http.ServeMux) {
	store, ok := a.store.(ownerGoalStore)
	if !ok {
		return
	}
	mux.HandleFunc("GET /api/v1/goals/snapshot", func(w http.ResponseWriter, r *http.Request) {
		snapshot, err := store.OwnerGoalSnapshot(r.Context())
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, snapshot)
	})
	mux.HandleFunc("GET /api/v1/goals/events", func(w http.ResponseWriter, r *http.Request) {
		streamEvents(a.httpCore, w, r, "goal.updated", nil, store.OwnerGoalEvents, func(event goalsdata.OwnerEvent) int64 { return event.Seq })
	})
}
