package http

import (
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"

	"context"
	"errors"
	"github.com/dearsprout/sprout/internal/features/ideas"
	"net/http"
)

func (a *ideaRoutes) registerIdeas(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/ideas", a.listIdeas)
	if store, ok := a.store.(ideaFeedbackStore); ok {
		mux.HandleFunc("POST /api/v1/ideas/{id}/decision", func(w http.ResponseWriter, r *http.Request) {
			id := r.PathValue("id")
			var input ideasdata.DecisionInput
			if !validID(w, id) || !readJSON(w, r, &input) {
				return
			}
			if err := store.DecideIdea(r.Context(), id, input); err != nil {
				a.fail(w, r, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		})
		mux.HandleFunc("POST /api/v1/ideas/{id}/feedback", func(w http.ResponseWriter, r *http.Request) {
			id := r.PathValue("id")
			var input ideasdata.FeedbackInput
			if !validID(w, id) || !readJSON(w, r, &input) {
				return
			}
			if err := store.FeedbackIdea(r.Context(), id, input); err != nil {
				a.fail(w, r, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		})
	}
	mux.HandleFunc("GET /api/v1/ideas/{id}", a.ideaDetail)
	mux.HandleFunc("POST /api/v1/ideas/{id}/execute", a.executeIdea)
}

// Keep this optional so stores implementing the original execution contract
// and existing test doubles retain the built-in catalogue.
type ideaCatalogStore interface {
	IdeaCatalog(context.Context) ([]ideasdata.Summary, error)
	IdeaDetail(context.Context, string) (ideasdata.Detail, error)
}

func (a *ideaRoutes) listIdeas(w http.ResponseWriter, r *http.Request) {
	if store, ok := a.store.(ideaCatalogStore); ok {
		list, err := store.IdeaCatalog(r.Context())
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, list)
		return
	}
	writeJSON(w, http.StatusOK, ideas.List())
}

func (a *ideaRoutes) ideaDetail(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validID(w, id) {
		return
	}
	detail, err := ideas.Get(id)
	if store, ok := a.store.(ideaCatalogStore); ok {
		detail, err = store.IdeaDetail(r.Context(), id)
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (a *ideaRoutes) executeIdea(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var input ideasdata.ExecuteInput
	if !validID(w, id) || !readJSON(w, r, &input) || !validID(w, input.SessionID) || !validID(w, input.RequestID) {
		return
	}
	for _, itemID := range input.ItemIDs {
		if !validID(w, itemID) {
			return
		}
	}
	execution, err := a.store.ExecuteIdea(r.Context(), id, input)
	if errors.Is(err, ideasdata.ErrRecentExecution) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.writeSession(w, r, http.StatusCreated, &execution, &execution.App)
}

type ideaFeedbackStore interface {
	DecideIdea(context.Context, string, ideasdata.DecisionInput) error
	FeedbackIdea(context.Context, string, ideasdata.FeedbackInput) error
}
