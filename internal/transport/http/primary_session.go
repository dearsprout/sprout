package http

import (
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"

	"context"

	"net/http"
)

type primarySessionStore interface {
	PrimarySession(context.Context) (chatdata.Session, error)
	EnsurePrimarySession(context.Context) (chatdata.Session, error)
}

func (a *conversationRoutes) registerPrimarySession(mux *http.ServeMux) {
	store, ok := a.store.(primarySessionStore)
	if !ok {
		return
	}
	mux.HandleFunc("GET /api/v1/sessions/primary", func(w http.ResponseWriter, r *http.Request) {
		session, err := store.PrimarySession(r.Context())
		if err != nil {
			a.failSessionChange(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, session)
	})
	mux.HandleFunc("PUT /api/v1/sessions/primary", func(w http.ResponseWriter, r *http.Request) {
		session, err := store.EnsurePrimarySession(r.Context())
		if err != nil {
			a.failSessionChange(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, session)
	})
}
