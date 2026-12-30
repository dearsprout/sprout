package http

import (
	"context"
	"net/http"

	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
)

type taskPort interface {
	CancelTask(context.Context, string, string) error
	CreateTask(context.Context, schedulesdata.Task) (schedulesdata.Task, error)
	Tasks(context.Context, string) ([]schedulesdata.Task, error)
}

type taskRoutes struct {
	*httpCore
	store         taskPort
	execAvailable bool
}

func (a *taskRoutes) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/tasks", a.tasks)
	mux.HandleFunc("POST /api/v1/tasks", a.createTask)
	mux.HandleFunc("POST /api/v1/tasks/{id}/cancel", a.cancelTask)
	a.registerTaskDetails(mux)
	a.registerTaskDirectory(mux)
	a.registerWatchers(mux)
}
