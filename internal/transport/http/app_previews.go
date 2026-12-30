package http

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

type AppPreviews interface {
	Key(context.Context, string, appsdata.PreviewVariant) (string, error)
	Image(context.Context, string, appsdata.PreviewVariant) (appsdata.PreviewImage, error)
}

func (a *appRoutes) registerAppPreviews(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/apps/{id}/_preview/thumbnail", func(w http.ResponseWriter, r *http.Request) {
		if !validID(w, r.PathValue("id")) {
			return
		}
		w.Header().Set("Cache-Control", revalidateMedia)
		query := r.URL.Query()
		variant := appsdata.PreviewVariant{Theme: query.Get("theme"), Layout: "desktop"}
		if variant.Theme == "" {
			variant.Theme = "light"
		}
		if query.Has("layout") {
			variant.Layout = query.Get("layout")
		}
		if !variant.Valid() || len(query["layout"]) > 1 {
			writeError(w, http.StatusBadRequest, "invalid preview theme or layout")
			return
		}
		if a.appPreviews == nil {
			writeError(w, http.StatusServiceUnavailable, "app preview unavailable")
			return
		}
		if match := r.Header.Get("If-None-Match"); match != "" && match != "*" {
			key, err := a.appPreviews.Key(r.Context(), r.PathValue("id"), variant)
			if err != nil {
				a.fail(w, r, err)
				return
			}
			if tag := strconv.Quote(key); mediaUnchanged(r, tag) {
				w.Header().Set("ETag", tag)
				w.Header().Set("X-Content-Type-Options", "nosniff")
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		image, err := a.appPreviews.Image(r.Context(), r.PathValue("id"), variant)
		if errors.Is(err, appsdata.ErrPreviewChanged) {
			writeError(w, http.StatusConflict, "app changed; reload preview")
			return
		}
		if errors.Is(err, appsdata.ErrPreviewUnavailable) || errors.Is(err, context.DeadlineExceeded) {
			a.logger.WarnContext(r.Context(), "app preview unavailable", telemetry.FailureAt("preview.read", err))
			writeError(w, http.StatusServiceUnavailable, "app preview unavailable")
			return
		}
		if err != nil {
			a.fail(w, r, err)
			return
		}
		etag := strconv.Quote(image.Key)
		w.Header().Set("ETag", etag)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if mediaUnchanged(r, etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Content-Length", strconv.Itoa(len(image.PNG)))
		_, _ = w.Write(image.PNG)
	})
}
