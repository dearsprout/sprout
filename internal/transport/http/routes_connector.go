package http

import (
	"net/http"

	connectorsapi "github.com/dearsprout/sprout/internal/features/connectors/api"
)

type connectorRoutes struct {
	*httpCore
	iosAlarmStore    iosAlarmStore
	connectorUpdates *connectorUpdates
	connectors       connectorsapi.ConnectorCatalog
}

func (a *connectorRoutes) register(mux *http.ServeMux) {
	if a.connectors != nil {
		mux.HandleFunc("GET /api/v1/connectors", a.listConnectors)
		if a.connectors.HasLiveGateway() {
			a.connectorUpdates = newConnectorUpdates()
			mux.HandleFunc("GET /api/v1/connectors/events", a.streamConnectorUpdates)
		}
		mux.HandleFunc("GET /api/v1/connectors/{id}", a.getConnector)
		mux.HandleFunc("POST /api/v1/connectors/{id}/install", a.installConnector)
		mux.HandleFunc("GET /api/v1/connectors/{id}/icon", a.getConnectorIcon)
		mux.HandleFunc("GET /api/v1/connectors/{id}/accounts", a.listConnectorAccounts)
		mux.HandleFunc("GET /api/v1/connectors/{id}/scopes/{method}/status", a.connectorScopeStatus)
		mux.HandleFunc("GET /api/v1/connectors/{id}/connect/info", a.connectorConnectInfo)
		mux.HandleFunc("POST /api/v1/connectors/{id}/reconnect", a.connectorReconnect)
		mux.HandleFunc("POST /api/v1/connectors/{id}/accounts/{accountId}/reconnect", a.connectorReconnect)
		mux.HandleFunc("POST /api/v1/connectors/{id}/scopes/{method}/link", a.connectorScopeLink)
		a.registerConnectorAccountLifecycle(mux)
		a.registerBuiltins(mux)
		a.registerConnectorMethodPermissions(mux)
	} else {
		mux.HandleFunc("GET /api/v1/connectors", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, http.StatusOK, []any{}) })
	}
}
