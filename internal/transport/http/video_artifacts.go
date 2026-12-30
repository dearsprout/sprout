package http

import (
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	"context"
	"errors"
	"fmt"

	"github.com/dearsprout/sprout/internal/shared/media"
	"io"
	"net/http"
	"strings"
	"time"
)

type videoArtifactStore interface {
	ImportVideo(context.Context, string, artifactsdata.VideoImport) (artifactsdata.VideoImportResult, bool, error)
}

type artifactStreamStore interface {
	OpenArtifactFile(context.Context, string, string) (artifactsdata.StreamMetadata, io.ReadSeekCloser, error)
}

func (a *artifactRoutes) registerVideoImports(mux *http.ServeMux, slots chan struct{}) {
	store, ok := a.store.(videoArtifactStore)
	if !ok {
		return
	}
	mux.HandleFunc("POST /api/v1/sessions/{id}/artifacts/videos", func(w http.ResponseWriter, r *http.Request) {
		sessionID := r.PathValue("id")
		if !validID(w, sessionID) {
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			writeError(w, http.StatusServiceUnavailable, "video import is busy")
			return
		}
		// Only the two admitted video uploads get a longer body deadline.
		controller := http.NewResponseController(w)
		if err := controller.SetReadDeadline(time.Now().Add(90 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			a.fail(w, r, err)
			return
		}
		input, ok := readVideoImport(w, r)
		if !ok {
			return
		}
		result, created, err := store.ImportVideo(r.Context(), sessionID, input)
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

func readVideoImport(w http.ResponseWriter, r *http.Request) (artifactsdata.VideoImport, bool) {
	var input artifactsdata.VideoImport
	r.Body = http.MaxBytesReader(w, r.Body, media.MaxVideoBytes+media.MaxThumbnailBytes+(32<<10))
	form, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, "video import requires a multipart form")
		return input, false
	}
	seen := make(map[string]bool, 5)
	for {
		part, err := form.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			badVideoForm(w, err)
			return input, false
		}
		field := part.FormName()
		if seen[field] {
			writeError(w, http.StatusBadRequest, "duplicate video form field")
			return input, false
		}
		seen[field] = true
		limit := 4096
		switch field {
		case "file":
			limit = media.MaxVideoBytes
		case "thumbnail":
			limit = media.MaxThumbnailBytes
		case "requestId", "attachToChat", "caption":
		default:
			writeError(w, http.StatusBadRequest, "unknown video form field")
			return input, false
		}
		value, err := io.ReadAll(io.LimitReader(part, int64(limit)+1))
		if err != nil {
			badVideoForm(w, err)
			return input, false
		}
		if len(value) > limit {
			writeError(w, http.StatusRequestEntityTooLarge, "video form field exceeded the limit")
			return input, false
		}
		_ = part.Close()
		switch field {
		case "file":
			input.Name, input.Content = part.FileName(), value
		case "thumbnail":
			input.Thumbnail = value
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

func badVideoForm(w http.ResponseWriter, err error) {
	var exceeded *http.MaxBytesError
	if errors.As(err, &exceeded) {
		writeError(w, http.StatusRequestEntityTooLarge, "video upload exceeded the limit")
	} else {
		writeError(w, http.StatusBadRequest, "invalid video upload form")
	}
}

func (a *artifactRoutes) serveArtifactStream(w http.ResponseWriter, r *http.Request, sessionID, id string) bool {
	store, ok := a.store.(artifactStreamStore)
	if !ok {
		return false
	}
	item, reader, err := store.OpenArtifactFile(r.Context(), sessionID, id)
	if errors.Is(err, recorderr.ErrNotFound) {
		return false
	}
	if err != nil {
		a.fail(w, r, err)
		return true
	}
	if item.Status == artifactsdata.ArtifactDeleted {
		writeError(w, http.StatusGone, "artifact deleted")
		return true
	}
	defer reader.Close()
	if strings.Count(r.Header.Get("Range"), ",") >= 8 {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", item.Size))
		writeError(w, http.StatusRequestedRangeNotSatisfiable, "too many media ranges")
		return true
	}
	if item.MediaType == "image/png" || item.MediaType == "image/jpeg" {
		item.ETag = artifactTag(item.Artifact, false)
	}
	artifactHeaders(w, r, item.Artifact, false, item.ETag)
	w.Header().Set("Cache-Control", immutableMedia)
	http.ServeContent(w, r, item.Name, item.ModifiedAt, reader)
	return true
}
