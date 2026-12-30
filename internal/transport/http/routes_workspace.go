package http

import (
	"net/http"

	workspacefs "github.com/dearsprout/sprout/internal/features/workspace/api"
)

type workspaceRoutes struct {
	*httpCore
	artifactPDF DocumentExporter
	fsSlots     chan struct{}
	workspaceFS workspacefs.Service
}

func (a *workspaceRoutes) register(mux *http.ServeMux) {
	a.registerWorkspaceFS(mux)
}
