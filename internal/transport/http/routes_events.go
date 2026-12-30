package http

import (
	"context"
	"net/http"
	"strings"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

type eventPort interface {
	Signal(context.Context, workdata.Signal) error
}

type eventRoutes struct {
	*httpCore
	store      eventPort
	textModels func() []string
}

func (a *eventRoutes) register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/hooks/events", a.signal)
}

func (a *eventRoutes) signal(w http.ResponseWriter, r *http.Request) {
	var signal workdata.Signal
	if !readJSON(w, r, &signal) || !validID(w, signal.SessionID) || !validID(w, signal.ID) {
		return
	}
	if strings.TrimSpace(signal.Text) == "" || len(signal.Text) > 8_000 {
		writeError(w, http.StatusBadRequest, "event text must contain between 1 and 8000 bytes")
		return
	}
	if signal.Research && len(a.textModels()) == 0 {
		writeError(w, http.StatusServiceUnavailable, "model is not configured")
		return
	}
	if err := a.store.Signal(r.Context(), signal); err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, struct {
		OK bool `json:"ok"`
	}{true})
}
