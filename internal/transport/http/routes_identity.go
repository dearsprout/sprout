package http

import (
	"context"
	"net/http"

	"github.com/dearsprout/sprout/internal/features/identity"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
)

type identityPort interface {
	Avatar(context.Context) (identitydata.AvatarState, error)
	CandidateAvatarAssets(context.Context, string) (identitydata.CandidateAssets, error)
	UpdateAvatar(context.Context, identitydata.AvatarUpdate) (identitydata.AvatarState, error)
}

type identityRoutes struct {
	*httpCore
	store       identityPort
	artifactPDF DocumentExporter
	avatarMedia identity.MediaService
	identity    identity.DocumentService
}

func (a *identityRoutes) register(mux *http.ServeMux) {
	if a.identity != nil && a.avatarMedia != nil {
		a.registerIdentity(mux)
	}
	if a.identity != nil {
		a.registerPersonaDocuments(mux)
	}
}
