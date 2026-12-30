package http

import (
	"context"
	"net/http"

	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
)

type appPort interface {
	Avatar(context.Context) (identitydata.AvatarState, error)
}

type appRoutes struct {
	*httpCore
	store       appPort
	appPreviews AppPreviews
	writeApps   func(w http.ResponseWriter, r *http.Request, status int, payload any, b appBatch)
}

func (a *appRoutes) register(mux *http.ServeMux) {
	a.registerStaticApps(mux)
	mux.HandleFunc("GET /api/v1/apps/style", appStyleHandler())
	a.registerAppPreviews(mux)
	a.registerDynamicApps(mux)
	a.registerDynamicAppSchedules(mux)
	a.registerDynamicAppTasks(mux)
}
