package http

import (
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"

	"context"
	"net/http"
)

type feedManagementStore interface {
	RegenerateFeed(context.Context, string, []string, string) (feeddata.Run, error)
	VisitFeedWithID(context.Context, string, []string, string) (feeddata.Visit, error)
	MutateFeedReaction(context.Context, string, *feeddata.Reaction, feeddata.Mutation) (feeddata.Post, error)
	PatchFeedPost(context.Context, string, feeddata.PatchPost) (feeddata.Post, error)
	DeleteFeedPost(context.Context, string, feeddata.Mutation) error
	MarkFeedSeen(context.Context, feeddata.SeenRequest) (feeddata.MutationResult, error)
	SearchFeed(context.Context, *feeddata.Cursor, int, string) (feeddata.Snapshot, error)
	ReorderFeed(context.Context, feeddata.OrderRequest) (feeddata.MutationResult, error)
}

func (a *feedRoutes) registerFeedManagement(mux *http.ServeMux, store feedManagementStore) {
	mux.HandleFunc("POST /api/v1/feed/regenerate", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			ID          string `json:"id"`
			OperationID string `json:"operationId"`
		}
		if !readJSON(w, r, &input) {
			return
		}
		if input.ID == "" {
			input.ID = input.OperationID
		} else if input.OperationID != "" && input.OperationID != input.ID {
			writeError(w, http.StatusBadRequest, "operation ID does not match id")
			return
		}
		if !validFeedID(w, input.ID) {
			return
		}
		run, err := store.RegenerateFeed(r.Context(), input.ID, a.textModels(), feedLocale(r))
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusAccepted, run)
	})
	mux.HandleFunc("GET /api/v1/feed/search", func(w http.ResponseWriter, r *http.Request) {
		before, limit, ok := feedPageRequest(w, r)
		if !ok {
			return
		}
		result, err := store.SearchFeed(r.Context(), before, limit, r.URL.Query().Get("q"))
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
	mux.HandleFunc("PATCH /api/v1/feed/posts/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var input feeddata.PatchPost
		if !validFeedID(w, id) || !readJSON(w, r, &input) {
			return
		}
		post, err := store.PatchFeedPost(r.Context(), id, input)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, post)
	})
	mux.HandleFunc("DELETE /api/v1/feed/posts/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var input feeddata.Mutation
		if !validFeedID(w, id) || r.ContentLength != 0 && !readJSON(w, r, &input) {
			return
		}
		if err := store.DeleteFeedPost(r.Context(), id, input); err != nil {
			a.fail(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/v1/feed/posts/{id}/seen", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var input struct {
			ID string `json:"id"`
		}
		if !validFeedID(w, id) || r.ContentLength != 0 && !readJSON(w, r, &input) {
			return
		}
		a.recordFeedSeen(w, r, store, feeddata.SeenRequest{ID: input.ID, PostIDs: []string{id}})
	})
	mux.HandleFunc("POST /api/v1/feed/posts/seen", func(w http.ResponseWriter, r *http.Request) {
		var input feeddata.SeenRequest
		if readJSON(w, r, &input) {
			a.recordFeedSeen(w, r, store, input)
		}
	})
	mux.HandleFunc("PUT /api/v1/feed/order", func(w http.ResponseWriter, r *http.Request) {
		var input feeddata.OrderRequest
		if !readJSON(w, r, &input) {
			return
		}
		result, err := store.ReorderFeed(r.Context(), input)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
}

func (a *feedRoutes) recordFeedSeen(w http.ResponseWriter, r *http.Request, store feedManagementStore, input feeddata.SeenRequest) {
	result, err := store.MarkFeedSeen(r.Context(), input)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
