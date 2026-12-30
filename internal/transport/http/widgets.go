package http

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"strings"

	widgetapi "github.com/dearsprout/sprout/internal/features/widgets/api"
	data "github.com/dearsprout/sprout/internal/features/widgets/contract"
)

//go:embed widget_shell.html
var widgetShell []byte

//go:embed widget_shell.csp
var widgetShellPolicy string

func (a *conversationRoutes) registerWidgets(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/widgets/shell", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", strings.TrimSpace(widgetShellPolicy))
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=(), accelerometer=(), gyroscope=(), magnetometer=(), display-capture=()")
		_, _ = w.Write(widgetShell)
	})
	store, ok := a.store.(widgetapi.Store)
	if !ok {
		return
	}
	service := widgetapi.Service{Store: store}
	const route = "/api/v1/sessions/{id}/widgets/{widget}"
	handle := func(w http.ResponseWriter, r *http.Request) {
		session, id := r.PathValue("id"), r.PathValue("widget")
		if !validID(w, session) {
			return
		}
		var response any
		var err error
		switch r.Pattern {
		case "GET " + route:
			response, err = service.Get(r.Context(), session, id)
		case "GET " + route + "/state":
			response, err = service.State(r.Context(), session, id)
		case "PUT " + route + "/state":
			var body struct {
				State   json.RawMessage `json:"state"`
				Version *int64          `json:"stateVersion"`
			}
			if !readJSON(w, r, &body) {
				return
			}
			if body.Version == nil {
				writeError(w, http.StatusBadRequest, "expected stateVersion")
				return
			}
			response, err = service.Update(r.Context(), session, id, data.State{Value: body.State, Version: *body.Version})
		}
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, response)
	}
	mux.HandleFunc("GET "+route, handle)
	mux.HandleFunc("GET "+route+"/state", handle)
	mux.HandleFunc("PUT "+route+"/state", handle)
}
