package http

import (
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"

	"context"
	"net/http"
)

type feedImageStore interface {
	FeedImage(context.Context, string, int) (publicwebcontract.Image, error)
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
		index, valid := map[string]int{"": 0, "0": 0, "1": 1, "2": 2}[r.URL.Query().Get("index")]
		if !valid {
			http.NotFound(w, r)
			return
		}
		image, err := store.FeedImage(r.Context(), id, index)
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
