package http

import (
	skills "github.com/dearsprout/sprout/internal/features/skills/api"
	"net/http"
)

func (a *skillRoutes) listSkills(w http.ResponseWriter, r *http.Request) {
	rows, err := a.skills.List(r.Context())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

func (a *skillRoutes) updateSkillEnablement(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Enabled  *bool  `json:"enabled"`
		Revision *int64 `json:"revision"`
	}
	if !readStrictJSON(w, r, &input) {
		return
	}
	if input.Enabled == nil || input.Revision == nil || *input.Revision < 0 {
		writeError(w, http.StatusBadRequest, "enabled and a nonnegative revision are required")
		return
	}
	a.updateSkill(w, r, skills.Change{Enabled: input.Enabled, Revision: *input.Revision})
}

func (a *skillRoutes) updateSkillGrant(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Granted  *bool  `json:"granted"`
		Revision *int64 `json:"revision"`
		Version  string `json:"version"`
	}
	if !readStrictJSON(w, r, &input) {
		return
	}
	if input.Granted == nil || input.Revision == nil || *input.Revision < 0 || input.Version == "" {
		writeError(w, http.StatusBadRequest, "granted, version, and a nonnegative revision are required")
		return
	}
	a.updateSkill(w, r, skills.Change{
		Capability: r.PathValue("capability"), Granted: *input.Granted, Version: input.Version, Revision: *input.Revision,
	})
}

func (a *skillRoutes) updateSkill(w http.ResponseWriter, r *http.Request, change skills.Change) {
	view, err := a.skills.Update(r.Context(), r.PathValue("id"), change)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}
