package http

import (
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	"context"

	"net/http"
	"strconv"
)

type messageActionStore interface {
	SetMessageReaction(context.Context, string, string, string) ([]chatdata.MessageReaction, error)
	DeleteMessage(context.Context, string, string) error
	SearchMessages(context.Context, string, int) ([]chatdata.MessageSearchHit, error)
}

// registerMessageActions serves reactions, deletion of the user's own messages and transcript search.
func (a *conversationRoutes) registerMessageActions(mux *http.ServeMux) {
	store, ok := a.store.(messageActionStore)
	if !ok {
		return
	}
	mux.HandleFunc("PUT /api/v1/sessions/{id}/messages/{message}/reaction", func(w http.ResponseWriter, r *http.Request) {
		sessionID, messageID := r.PathValue("id"), r.PathValue("message")
		if !validID(w, sessionID) {
			return
		}
		if !chatdata.ValidMessageID(messageID) {
			a.fail(w, r, recorderr.ErrNotFound)
			return
		}
		var input struct {
			Emoji string `json:"emoji"`
		}
		if !readJSON(w, r, &input) {
			return
		}
		reactions, err := store.SetMessageReaction(r.Context(), sessionID, messageID, input.Emoji)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			Reactions []chatdata.MessageReaction `json:"reactions"`
		}{nonnil(reactions)})
	})
	mux.HandleFunc("DELETE /api/v1/sessions/{id}/messages/{message}", func(w http.ResponseWriter, r *http.Request) {
		sessionID, messageID := r.PathValue("id"), r.PathValue("message")
		if !validID(w, sessionID) {
			return
		}
		if !chatdata.ValidMessageID(messageID) {
			a.fail(w, r, recorderr.ErrNotFound)
			return
		}
		if err := store.DeleteMessage(r.Context(), sessionID, messageID); err != nil {
			a.fail(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/v1/messages/search", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		limit := 30
		if raw := query.Get("limit"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > 100 {
				writeError(w, http.StatusBadRequest, "invalid search limit")
				return
			}
			limit = n
		}
		hits, err := store.SearchMessages(r.Context(), query.Get("q"), limit)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		b := appBatch{}
		for i := range hits {
			if hits[i].SessionKind == chatdata.SessionApp {
				b.add(hits[i].SessionID, &hits[i].Icon)
			}
		}
		a.writeApps(w, r, http.StatusOK, nonnil(hits), b)
	})
}
