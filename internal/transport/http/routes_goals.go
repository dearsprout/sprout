package http

import (
	"context"
	"net/http"

	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
)

type goalPort interface {
	CreateGoal(context.Context, string, goalsdata.Creation) (goalsdata.Goal, error)
	GoalEntries(context.Context, string, string, *goalsdata.Cursor) ([]goalsdata.Entry, error)
	GoalSnapshot(context.Context, string) (goalsdata.Snapshot, error)
	Goals(context.Context, string) ([]goalsdata.Goal, error)
	UpdateGoal(context.Context, string, string, goalsdata.Change) (goalsdata.Goal, error)
}

type goalRoutes struct {
	*httpCore
	store goalPort
}

func (a *goalRoutes) register(mux *http.ServeMux) {
	a.registerOwnerGoals(mux)
	mux.HandleFunc("GET /api/v1/sessions/{id}/goals", a.goals)
	mux.HandleFunc("GET /api/v1/sessions/{id}/goals/snapshot", a.goalSnapshot)
	mux.HandleFunc("POST /api/v1/sessions/{id}/goals", a.createGoal)
	mux.HandleFunc("PATCH /api/v1/sessions/{id}/goals/{goal}", a.updateGoal)
	a.registerGoalDeletion(mux)
	mux.HandleFunc("GET /api/v1/sessions/{id}/goals/{goal}/entries", a.goalEntries)
}
