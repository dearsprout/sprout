package http

import (
	connectorcontract "github.com/dearsprout/sprout/internal/features/connectors/api"

	"errors"
	"net/http"
)

func (a *connectorRoutes) registerConnectorMethodPermissions(mux *http.ServeMux) {
	const route = "/api/v1/connectors/{id}/permissions"
	mux.HandleFunc("GET "+route, func(w http.ResponseWriter, r *http.Request) {
		ticket := a.connectorReadTicket()
		id := r.PathValue("id")
		snapshot, err := a.connectors.MethodPermissions(r.Context(), id)
		if err == nil {
			a.observeMethodPermissions(ticket, id, snapshot)
		}
		a.writeMethodPermissions(w, r, snapshot, err)
	})
	mux.HandleFunc("PATCH "+route, func(w http.ResponseWriter, r *http.Request) {
		var change connectorcontract.MethodPermissionChange
		if !readStrictJSON(w, r, &change) {
			return
		}
		id := r.PathValue("id")
		snapshot, err := a.connectors.SetMethodPermission(r.Context(), id, change)
		if err == nil {
			a.observeMethodPermissions(a.connectorReadTicket(), id, snapshot)
		}
		a.writeMethodPermissions(w, r, snapshot, err)
	})
	mux.HandleFunc("DELETE "+route, func(w http.ResponseWriter, r *http.Request) {
		var change struct {
			Revision string `json:"revision"`
		}
		if !readStrictJSON(w, r, &change) {
			return
		}
		id := r.PathValue("id")
		snapshot, err := a.connectors.ResetMethodPermissions(r.Context(), id, change.Revision)
		if err == nil {
			a.observeMethodPermissions(a.connectorReadTicket(), id, snapshot)
		}
		a.writeMethodPermissions(w, r, snapshot, err)
	})
}

func (a *connectorRoutes) observeMethodPermissions(ticket uint64, id string, snapshot connectorcontract.MethodPermissionSnapshot) {
	if ticket != 0 {
		a.connectorUpdates.observe(ticket, connectorObservationKey{connector: id, kind: "method_permissions"}, snapshot.Revision)
	}
}

func (a *connectorRoutes) writeMethodPermissions(w http.ResponseWriter, r *http.Request, snapshot connectorcontract.MethodPermissionSnapshot, err error) {
	switch {
	case errors.Is(err, connectorcontract.ErrInvalidInvocation):
		writeError(w, http.StatusBadRequest, "invalid connector method, mode or revision")
	case errors.Is(err, connectorcontract.ErrPermissionDenied):
		writeError(w, http.StatusForbidden, "connector permission change is not allowed")
	case errors.Is(err, connectorcontract.ErrPermissionConflict):
		writeError(w, http.StatusConflict, "revision_conflict")
	case errors.Is(err, connectorcontract.ErrPermissionWriteUnknown):
		writeError(w, http.StatusServiceUnavailable, "outcome_unknown")
	default:
		a.writeConnectorResponse(w, r, snapshot, err)
	}
}
