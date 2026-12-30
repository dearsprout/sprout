package http

import (
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"

	"context"
	"net/http"
)

type feedWirePostStore interface {
	FeedWirePost(context.Context, string) (feeddata.Post, error)
	ShareFeedPost(context.Context, string) (feeddata.Post, error)
}

func (a *feedRoutes) registerFeedWire(mux *http.ServeMux) {
	if store, ok := a.feedWireJobStore, a.feedWireJobStore != nil; ok {
		a.registerFeedWireJobs(mux, store)
	}
	if store, ok := a.feedWirePostStore, a.feedWirePostStore != nil; ok {
		mux.HandleFunc("POST /api/v1/feed/posts/{id}/share", func(w http.ResponseWriter, r *http.Request) {
			id := r.PathValue("id")
			if !validFeedID(w, id) {
				return
			}
			post, err := store.ShareFeedPost(r.Context(), id)
			if err != nil {
				a.fail(w, r, err)
				return
			}
			writeJSON(w, http.StatusOK, post)
		})
	}
}
