package http

import (
	"net/http"
)

func (a *connectorRoutes) registerConnectorAccountLifecycle(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/connectors/{id}/accounts/link", a.connectorAddAccount)
	mux.HandleFunc("POST /api/v1/connectors/{id}/disconnect", a.connectorDisconnect)
	mux.HandleFunc("POST /api/v1/connectors/{id}/accounts/{accountId}/unlink", a.connectorUnlink)
}

func (a *connectorRoutes) connectorAddAccount(w http.ResponseWriter, r *http.Request) {
	if !readConnectorLifecycleInput(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	info, err := a.connectors.AddAccount(r.Context(), r.PathValue("id"))
	a.writeConnectorResponse(w, r, info, err)
}

func (a *connectorRoutes) connectorDisconnect(w http.ResponseWriter, r *http.Request) {
	if !readConnectorLifecycleInput(w, r) {
		return
	}
	result, err := a.connectors.Disconnect(r.Context(), r.PathValue("id"))
	if err == nil && result.Disconnected {
		a.connectorUpdates.publish()
	}
	a.writeConnectorResponse(w, r, result, err)
}

func (a *connectorRoutes) connectorUnlink(w http.ResponseWriter, r *http.Request) {
	if !readConnectorLifecycleInput(w, r) {
		return
	}
	result, err := a.connectors.Unlink(r.Context(), r.PathValue("id"), r.PathValue("accountId"))
	a.writeConnectorResponse(w, r, result, err)
}

func readConnectorLifecycleInput(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "connector lifecycle target must be specified in the path")
		return false
	}
	if r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 {
		return true
	}
	var empty struct{}
	return readStrictJSON(w, r, &empty)
}
