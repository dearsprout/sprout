package http

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/features/voice/catalog"
	"net/http"
)

func (a *audioRoutes) registerVoices(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/voice/catalog", func(w http.ResponseWriter, r *http.Request) {
		provider, err := a.voiceProvider(r.Context())
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, a.voices.Catalog(provider))
	})
	mux.HandleFunc("GET /api/v1/voice/catalog/{id}/preview", a.serveVoicePreview)
	mux.HandleFunc("GET /api/v1/voice/current", func(w http.ResponseWriter, r *http.Request) {
		provider, err := a.voiceProvider(r.Context())
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, a.voices.Current(provider))
	})
	mux.HandleFunc("PUT /api/v1/voice/current", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			VoiceID json.RawMessage `json:"voiceId"`
		}
		if !readJSON(w, r, &input) {
			return
		}
		var id *string
		if err := json.Unmarshal(input.VoiceID, &id); err != nil {
			writeError(w, http.StatusBadRequest, "voiceId must be a voice ID or null")
			return
		}
		provider, err := a.voiceProvider(r.Context())
		if err != nil {
			a.fail(w, r, err)
			return
		}
		selected, err := a.voices.Select(id, provider)
		if errors.Is(err, catalog.ErrVoiceCatalogUnknown) {
			writeError(w, http.StatusServiceUnavailable, err.Error())
			return
		}
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, selected)
	})
}

func (a *audioRoutes) serveVoicePreview(w http.ResponseWriter, r *http.Request) {
	provider, err := a.voiceProvider(r.Context())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	clip, err := a.voices.Preview(r.PathValue("id"), provider)
	if errors.Is(err, catalog.ErrVoiceCatalogUnknown) {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", clip.MediaType)
	w.Header().Set("ETag", fmt.Sprintf("\"%x\"", sha256.Sum256(clip.Content)))
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	http.ServeContent(w, r, "preview.mp3", clip.ModifiedAt, bytes.NewReader(clip.Content))
}

func (a *audioRoutes) voiceProvider(ctx context.Context) (string, error) {
	if a.modelSettings == nil {
		return "", nil
	}
	provider, _, err := a.modelSettings.CallChoice(ctx)
	return provider, err
}
