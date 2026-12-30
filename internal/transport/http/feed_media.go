package http

import (
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"

	"context"
	"net/http"
)

type feedImageStore interface {
	FeedImage(context.Context, string) (publicwebcontract.Image, error)
}

func (a *feedRoutes) registerFeedMedia(mux *http.ServeMux) {
	store, ok := a.feedImageStore, a.feedImageStore != nil
	if !ok {
		return
	}
	mux.HandleFunc("GET /api/v1/feed/posts/{id}/image", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !validFeedID(w, id) {
			return
		}
		image, err := store.FeedImage(r.Context(), id)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		w.Header().Set("Content-Type", image.MediaType)
		w.Header().Set("Cache-Control", "private, no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(image.Data)
	})
}
