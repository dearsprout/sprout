package http

import (
	"net/http"

	"github.com/dearsprout/sprout/internal/features/modelsettings"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

type modelRoutes struct {
	*httpCore
	modelSettings modelsettings.SettingsService
	models        []string
}

func (a *modelRoutes) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/models", a.listModels)
	if a.modelSettings != nil {
		a.registerModelSettings(mux)
	}
}

func (a *modelRoutes) listModels(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, nonnil(a.textModels()))
}

func (a *modelRoutes) textModels() []string {
	if a.modelSettings != nil {
		return a.modelSettings.TextModels()
	}
	return a.models
}
func (a *modelRoutes) modelRequest(requested string) workdata.ModelRequest {
	return workdata.ModelRequest{Requested: requested, Candidates: a.textModels()}
}
