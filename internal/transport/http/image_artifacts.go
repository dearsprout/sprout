package http

import (
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"

	"context"
	"errors"

	"github.com/dearsprout/sprout/internal/shared/media"
	"io"
	"net/http"
	"time"
)

type imageArtifactStore interface {
	ImportImage(context.Context, string, artifactsdata.ImageImport) (artifactsdata.ImageImportResult, bool, error)
}

func (a *artifactRoutes) registerImageImports(mux *http.ServeMux, slots chan struct{}) {
	store, ok := a.store.(imageArtifactStore)
	if !ok {
		return
	}
	mux.HandleFunc("POST /api/v1/sessions/{id}/artifacts/images", func(w http.ResponseWriter, r *http.Request) {
		sessionID := r.PathValue("id")
		if !validID(w, sessionID) {
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			w.Header().Set("Retry-After", "1")
			writeError(w, http.StatusServiceUnavailable, "image import is busy")
			return
		}
		// Only the two admitted image uploads get a longer body deadline.
		controller := http.NewResponseController(w)
		if err := controller.SetReadDeadline(time.Now().Add(90 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			a.fail(w, r, err)
			return
		}
		input, ok := readImageImport(w, r)
		if !ok {
			return
		}
		result, created, err := store.ImportImage(r.Context(), sessionID, input)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		status := http.StatusOK
		if created {
			status = http.StatusCreated
		}
		writeJSON(w, status, result)
	})
}

func readImageImport(w http.ResponseWriter, r *http.Request) (artifactsdata.ImageImport, bool) {
	var input artifactsdata.ImageImport
	r.Body = http.MaxBytesReader(w, r.Body, media.MaxImageBytes+(32<<10))
	form, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, "image import requires a multipart form")
		return input, false
	}
	seen := make(map[string]bool, 5)
	for {
		part, err := form.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			badImageForm(w, err)
			return input, false
		}
		field := part.FormName()
		if seen[field] {
			writeError(w, http.StatusBadRequest, "duplicate image form field")
			return input, false
		}
		seen[field] = true
		limit := 4096
		switch field {
		case "file":
			limit = media.MaxImageBytes
		case "requestId", "attachToChat", "caption":
		default:
			writeError(w, http.StatusBadRequest, "unknown image form field")
			return input, false
		}
		value, err := io.ReadAll(io.LimitReader(part, int64(limit)+1))
		if err != nil {
			badImageForm(w, err)
			return input, false
		}
		if len(value) > limit {
			writeError(w, http.StatusRequestEntityTooLarge, "image form field exceeded the limit")
			return input, false
		}
		_ = part.Close()
		switch field {
		case "file":
			input.Name, input.Content = part.FileName(), value
		case "requestId":
			input.RequestID = string(value)
		case "caption":
			input.Caption = string(value)
		case "attachToChat":
			switch string(value) {
			case "true":
				input.AttachToChat = true
			case "false":
			default:
				writeError(w, http.StatusBadRequest, "attachToChat must be true or false")
				return input, false
			}
		}
	}
	return input, validID(w, input.RequestID)
}

func badImageForm(w http.ResponseWriter, err error) {
	var exceeded *http.MaxBytesError
	if errors.As(err, &exceeded) {
		writeError(w, http.StatusRequestEntityTooLarge, "image upload exceeded the limit")
	} else {
		writeError(w, http.StatusBadRequest, "invalid image upload form")
	}
}
