package http

import (
	"context"
	"net/http"

	artifactsapi "github.com/dearsprout/sprout/internal/features/artifacts/api"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

type artifactPort interface {
	Artifact(context.Context, string, string) (artifactsdata.Artifact, error)
	ArtifactContent(context.Context, string, string, bool) (artifactsdata.Artifact, []byte, error)
	Artifacts(context.Context, string) ([]artifactsdata.Artifact, error)
	DeleteArtifact(context.Context, string, string) error
	Resources(context.Context, string, string) ([]workdata.Resource, error)
}

type artifactRoutes struct {
	*httpCore
	store           artifactPort
	artifactPDF     DocumentExporter
	imageGeneration func() bool
	modelImageInput func(string) bool
	textModels      func() []string
	videoGeneration func() bool
	videoThumbnails artifactsapi.VideoThumbnails
}

func (a *artifactRoutes) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/sessions/{id}/files", a.file)
	a.registerArtifacts(mux)
}
