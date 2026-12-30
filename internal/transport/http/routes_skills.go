package http

import (
	"net/http"

	skills "github.com/dearsprout/sprout/internal/features/skills/api"
)

type skillRoutes struct {
	*httpCore
	skills skills.Directory
}

func (a *skillRoutes) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/skills", a.listSkills)
	mux.HandleFunc("PATCH /api/v1/skills/{id}/enablement", a.updateSkillEnablement)
	mux.HandleFunc("PUT /api/v1/skills/{id}/grants/{capability}", a.updateSkillGrant)
}
