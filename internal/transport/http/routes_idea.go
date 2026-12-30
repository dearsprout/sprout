package http

import (
	"context"
	"net/http"

	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
)

type ideaPort interface {
	ExecuteIdea(context.Context, string, ideasdata.ExecuteInput) (ideasdata.Execution, error)
}

type ideaRoutes struct {
	*httpCore
	store        ideaPort
	writeSession func(w http.ResponseWriter, r *http.Request, status int, payload any, s *chatdata.Session)
}

func (a *ideaRoutes) register(mux *http.ServeMux) {
	a.registerIdeas(mux)
}
