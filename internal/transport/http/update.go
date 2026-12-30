package http

import (
	"errors"
	"net/http"

	updates "github.com/dearsprout/sprout/internal/features/updates/contract"
)

type UpdateMode struct {
	Mode string `json:"mode"`
}

func registerUpdates(mux *http.ServeMux, service updates.Service) {
	mux.HandleFunc("GET /api/v1/server/update", func(w http.ResponseWriter, r *http.Request) {
		if service == nil {
			RuntimeUnavailable(w)
			return
		}
		writeJSON(w, http.StatusOK, service.Status())
	})
	mux.HandleFunc("POST /api/v1/server/update/check", func(w http.ResponseWriter, r *http.Request) {
		if service == nil {
			RuntimeUnavailable(w)
			return
		}
		status, err := service.Check(r.Context())
		if err != nil {
			updateError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, status)
	})
	mux.HandleFunc("POST /api/v1/server/update/apply", func(w http.ResponseWriter, r *http.Request) {
		if service == nil {
			RuntimeUnavailable(w)
			return
		}
		if r.ContentLength != 0 && !readStrictJSON(w, r, &struct{}{}) {
			return
		}
		status, err := service.Apply(r.Context())
		if err != nil {
			updateError(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, status)
	})
	mux.HandleFunc("PATCH /api/v1/server/update", func(w http.ResponseWriter, r *http.Request) {
		if service == nil {
			RuntimeUnavailable(w)
			return
		}
		var req UpdateMode
		if !readStrictJSON(w, r, &req) {
			return
		}
		status, err := service.SetMode(r.Context(), req.Mode)
		if err != nil {
			updateError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, status)
	})
}

func updateError(w http.ResponseWriter, err error) {
	var p *updates.UpdateProblem
	if !errors.As(err, &p) {
		writeError(w, 500, "internal_error")
		return
	}
	response := HTTPError{Code: p.Code, Error: p.Message}
	switch p.Code {
	case "invalid_params":
		writeJSON(w, 400, response)
	case "update_fetch_failed", "update_invalid_manifest":
		writeJSON(w, 502, response)
	case "update_failed":
		writeJSON(w, 500, response)
	default:
		writeJSON(w, 409, response)
	}

}
