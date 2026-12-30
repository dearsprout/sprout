package http

import (
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"

	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/dearsprout/sprout/internal/shared/media"
)

type uploadStore interface {
	StageUpload(context.Context, artifactsdata.UploadInput) (artifactsdata.Upload, bool, error)
	UploadThumbnail(context.Context, string) ([]byte, error)
	DeleteUpload(context.Context, string) error
}

func (a *artifactRoutes) registerUploads(mux *http.ServeMux, slots chan struct{}) {
	store, ok := a.store.(uploadStore)
	if !ok {
		return
	}
	type kind struct {
		MaxBytes   int      `json:"maxBytes"`
		MediaTypes []string `json:"mediaTypes"`
	}
	mux.HandleFunc("GET /api/v1/uploads/capabilities", func(w http.ResponseWriter, r *http.Request) {
		modelReceivesImages := false
		if ids := a.textModels(); a.modelImageInput != nil && len(ids) > 0 {
			modelReceivesImages = a.modelImageInput(ids[0])
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{
			"available": true, "maxAttachmentsPerMessage": artifactsdata.MaxAttachmentsPerMessage,
			"expiresAfterSeconds": int(artifactsdata.UploadLifetime / time.Second), "modelReceivesImages": modelReceivesImages,
			"kinds": map[string]kind{
				"image": {media.MaxImageBytes, []string{"image/jpeg", "image/png", "image/webp", "image/gif"}},
				"video": {media.MaxVideoBytes, []string{"video/mp4"}},
				"file":  {artifactsdata.MaxWorkspaceTextBytes, []string{"text/plain", "text/markdown"}},
			},
		})
	})
	mux.HandleFunc("POST /api/v1/uploads", func(w http.ResponseWriter, r *http.Request) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			w.Header().Set("Retry-After", "1")
			writeError(w, http.StatusServiceUnavailable, "attachment upload is busy")
			return
		}
		if err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(90 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			a.fail(w, r, err)
			return
		}
		input, ok := readUpload(w, r)
		if !ok {
			return
		}
		receipt, created, err := store.StageUpload(r.Context(), input)
		switch {
		case errors.Is(err, artifactsdata.ErrUploadTooLarge):
			writeError(w, http.StatusRequestEntityTooLarge, err.Error())
		case errors.Is(err, artifactsdata.ErrUploadType):
			writeError(w, http.StatusUnsupportedMediaType, err.Error())
		case err != nil:
			a.fail(w, r, err)
		case created:
			writeJSON(w, http.StatusCreated, receipt)
		default:
			writeJSON(w, http.StatusOK, receipt)
		}
	})
	mux.HandleFunc("GET /api/v1/uploads/{upload}/thumbnail", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("upload")
		if !artifactsdata.ValidUploadID(id) {
			writeError(w, http.StatusBadRequest, "invalid upload ID")
			return
		}
		thumbnail, err := store.UploadThumbnail(r.Context(), id)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(thumbnail)
	})
	mux.HandleFunc("DELETE /api/v1/uploads/{upload}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("upload")
		if !artifactsdata.ValidUploadID(id) {
			writeError(w, http.StatusBadRequest, "invalid upload ID")
			return
		}
		if err := store.DeleteUpload(r.Context(), id); err != nil {
			a.fail(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

func readUpload(w http.ResponseWriter, r *http.Request) (artifactsdata.UploadInput, bool) {
	var input artifactsdata.UploadInput
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "multipart/form-data" {
		writeError(w, http.StatusBadRequest, "attachment upload requires multipart/form-data")
		return input, false
	}
	r.Body = http.MaxBytesReader(w, r.Body, media.MaxVideoBytes+media.MaxThumbnailBytes+(32<<10))
	form, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, "attachment upload requires multipart/form-data")
		return input, false
	}
	seen := make(map[string]bool, 3)
	for {
		part, err := form.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			writeUploadFormError(w, err)
			return input, false
		}
		field := part.FormName()
		if seen[field] {
			writeError(w, http.StatusBadRequest, "duplicate attachment form field")
			return input, false
		}
		seen[field] = true
		var limit int
		switch field {
		case "requestId":
			limit = 512
		case "file":
			limit = media.MaxVideoBytes
		case "thumbnail":
			limit = media.MaxThumbnailBytes
		default:
			writeError(w, http.StatusBadRequest, "unknown attachment form field")
			return input, false
		}
		// Read at most one more byte than the field's maximum.
		value, err := io.ReadAll(io.LimitReader(part, int64(limit)+1))
		if err != nil {
			writeUploadFormError(w, err)
			return input, false
		}
		if len(value) > limit {
			if field == "requestId" {
				writeError(w, http.StatusBadRequest, "invalid upload request ID")
				return input, false
			}
			writeError(w, http.StatusRequestEntityTooLarge, "attachment form field exceeded the limit")
			return input, false
		}
		switch field {
		case "requestId":
			input.RequestID = string(value)
		case "file":
			input.Name, input.Content = part.FileName(), value
		case "thumbnail":
			if len(value) == 0 {
				writeError(w, http.StatusBadRequest, "empty thumbnail")
				return input, false
			}
			input.Thumbnail = value
		}
	}
	return input, true
}

func writeUploadFormError(w http.ResponseWriter, err error) {
	var over *http.MaxBytesError
	if errors.As(err, &over) {
		writeError(w, http.StatusRequestEntityTooLarge, "attachment body exceeded the limit")
		return
	}
	writeError(w, http.StatusBadRequest, "invalid attachment form")
}
