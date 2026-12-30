package http

import (
	"bytes"
	stickersapi "github.com/dearsprout/sprout/internal/features/stickers/api"
	data "github.com/dearsprout/sprout/internal/features/stickers/contract"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
)

type stickerRoutes struct {
	*httpCore
	service stickersapi.Library
}

func (a *stickerRoutes) register(mux *http.ServeMux) {
	if a.service == nil {
		return
	}
	mux.HandleFunc("GET /api/v1/stickers", a.list)
	mux.HandleFunc("POST /api/v1/stickers", a.add)
	mux.HandleFunc("PATCH /api/v1/stickers/{id}", a.update)
	mux.HandleFunc("DELETE /api/v1/stickers/{id}", a.delete)
	mux.HandleFunc("GET /api/v1/stickers/{id}/content", a.content)
}

func (a *stickerRoutes) list(w http.ResponseWriter, r *http.Request) {
	items, err := a.service.List(r.Context())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Stickers []data.Sticker `json:"stickers"`
	}{nonnil(items)})
}

func (a *stickerRoutes) add(w http.ResponseWriter, r *http.Request) {
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	var raw []byte
	var src *data.StickerSource
	switch {
	case media == "application/json":
		var input data.StickerSource
		if !readJSON(w, r, &input) || !validID(w, input.SessionID) || !validID(w, input.ArtifactID) {
			return
		}
		src = &input
	case strings.HasPrefix(media, "image/"):
		var err error
		raw, err = io.ReadAll(http.MaxBytesReader(w, r.Body, data.MaxInput))
		if err != nil {
			writeError(w, http.StatusRequestEntityTooLarge, "invalid or oversized sticker")
			return
		}
	default:
		writeError(w, http.StatusUnsupportedMediaType, "expected image or application/json")
		return
	}
	item, created, err := a.service.Add(r.Context(), raw, src)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, item)
}

func (a *stickerRoutes) update(w http.ResponseWriter, r *http.Request) {
	var input data.StickerChange
	if !readJSON(w, r, &input) {
		return
	}
	item, err := a.service.Update(r.Context(), r.PathValue("id"), input)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (a *stickerRoutes) delete(w http.ResponseWriter, r *http.Request) {
	if err := a.service.Delete(r.Context(), r.PathValue("id")); err != nil {
		a.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *stickerRoutes) content(w http.ResponseWriter, r *http.Request) {
	item, err := a.service.Content(r.Context(), r.PathValue("id"))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", item.MediaType)
	w.Header().Set("ETag", `"`+item.SHA256+`"`)
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	http.ServeContent(w, r, r.PathValue("id"), time.Time{}, bytes.NewReader(item.Bytes))
}
