package http

import (
	"context"
	"net/http"
	"time"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

type followupPort interface {
	SetSettings(context.Context, string, workdata.Settings) error
	Settings(context.Context, string) (workdata.Settings, error)
}

type followupRoutes struct {
	*httpCore
	store followupPort
}

func (a *followupRoutes) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/followup", a.getFollowupSettings)
	mux.HandleFunc("PUT /api/v1/followup", a.setFollowupSettings)
}

// The client edits delivery controls. Conversational guidance stays private
// to the follow-up tools and background decisions.
type FollowupSettings struct {
	Followups bool   `json:"followups"`
	QuietFrom string `json:"quietFrom,omitempty"`
	QuietTo   string `json:"quietTo,omitempty"`
	TimeZone  string `json:"timeZone,omitempty"`
}

func (a *followupRoutes) getFollowupSettings(w http.ResponseWriter, r *http.Request) {
	session := r.URL.Query().Get("sessionId")
	if !validID(w, session) {
		return
	}
	current, err := a.store.Settings(r.Context(), session)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, FollowupSettings{current.Followups, current.QuietFrom, current.QuietTo, current.TimeZone})
}

func (a *followupRoutes) setFollowupSettings(w http.ResponseWriter, r *http.Request) {
	session := r.URL.Query().Get("sessionId")
	if !validID(w, session) {
		return
	}
	var input FollowupSettings
	if !readJSON(w, r, &input) {
		return
	}
	_, from := time.Parse("15:04", input.QuietFrom)
	_, until := time.Parse("15:04", input.QuietTo)
	if (input.QuietFrom != "" || input.QuietTo != "") && (from != nil || until != nil) || !zoneValid(input.TimeZone) {
		writeError(w, http.StatusBadRequest, "invalid quiet hours or time zone")
		return
	}
	current, err := a.store.Settings(r.Context(), session)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	current.Followups, current.QuietFrom, current.QuietTo, current.TimeZone = input.Followups, input.QuietFrom, input.QuietTo, input.TimeZone
	if err := a.store.SetSettings(r.Context(), session, current); err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, input)
}
