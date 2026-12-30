package http

import (
	"net/http"

	connectorsapi "github.com/dearsprout/sprout/internal/features/connectors/api"
	permissionsapi "github.com/dearsprout/sprout/internal/features/permissions/api"
)

type permissionsRoutes struct {
	*httpCore
	browserGrants      permissionsapi.BrowserGrantService
	connectors         connectorsapi.ConnectorCatalog
	dynamicPermissions permissionsapi.DynamicPermissionService
	execAvailable      bool
	permissions        permissionsapi.PermissionService
}

func (a *permissionsRoutes) register(mux *http.ServeMux) {
	a.registerPermissions(mux)
}
