package http

import (
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"

	"bytes"
	"crypto/sha256"
	"fmt"
	documentpdf "github.com/dearsprout/sprout/internal/features/artifacts/pdf"

	"github.com/dearsprout/sprout/internal/shared/media"
	"mime"
	"net/http"
	"strings"
)

func (a *artifactRoutes) registerArtifacts(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/artifacts/capabilities", a.artifactCapabilities)
	mux.HandleFunc("GET /api/v1/sessions/{id}/artifacts", a.listArtifacts)
	mux.HandleFunc("GET /api/v1/sessions/{id}/artifacts/{artifact}", a.getArtifact)
	mux.HandleFunc("GET /api/v1/sessions/{id}/artifacts/{artifact}/content", a.artifactBytes(false))
	mux.HandleFunc("GET /api/v1/sessions/{id}/artifacts/{artifact}/thumbnail", a.artifactBytes(true))
	mux.HandleFunc("GET /api/v1/sessions/{id}/artifacts/{artifact}/pdf", a.exportArtifactPDF)
	mux.HandleFunc("DELETE /api/v1/sessions/{id}/artifacts/{artifact}", a.deleteArtifact)
	slots := make(chan struct{}, 2)
	a.registerVideoImports(mux, slots)
	a.registerImageImports(mux, slots)
	a.registerUploads(mux, slots)
}

func (a *artifactRoutes) artifactCapabilities(w http.ResponseWriter, _ *http.Request) {
	type textCapability struct {
		Available bool `json:"available"`
	}
	type imageCapability struct {
		ImportAvailable bool     `json:"importAvailable"`
		MaxBytes        int      `json:"maxBytes"`
		Configured      bool     `json:"configured"`
		MediaTypes      []string `json:"mediaTypes"`
	}
	type videoCapability struct {
		ImportAvailable      bool     `json:"importAvailable"`
		GenerationConfigured bool     `json:"generationConfigured"`
		MediaTypes           []string `json:"mediaTypes"`
		MaxBytes             int      `json:"maxBytes"`
	}
	type pdfCapability struct {
		Available      bool     `json:"available"`
		MediaTypes     []string `json:"mediaTypes"`
		MaxSourceBytes int      `json:"maxSourceBytes"`
	}
	_, canImportImage := a.store.(imageArtifactStore)
	imageTypes := []string{}
	configured := a.imageGeneration != nil && a.imageGeneration()
	if configured || canImportImage {
		imageTypes = append(imageTypes, "image/png", "image/jpeg")
	}
	_, canImport := a.store.(videoArtifactStore)
	video := videoCapability{ImportAvailable: canImport, GenerationConfigured: a.videoGeneration != nil && a.videoGeneration(), MediaTypes: []string{}}
	if canImport || video.GenerationConfigured {
		video.MediaTypes = []string{artifactsdata.VideoMediaType}
		video.MaxBytes = media.MaxVideoBytes
	}
	pdf := pdfCapability{pdfAvailable(a.artifactPDF), documentpdf.MediaTypes(), artifactsdata.MaxWorkspaceTextBytes}
	writeJSON(w, http.StatusOK, struct {
		Text  textCapability  `json:"text"`
		Image imageCapability `json:"image"`
		Video videoCapability `json:"video"`
		PDF   pdfCapability   `json:"pdf"`
	}{Text: textCapability{true}, Image: imageCapability{Configured: configured, MediaTypes: imageTypes, ImportAvailable: canImportImage, MaxBytes: media.MaxImageBytes}, Video: video, PDF: pdf})
}

func (a *artifactRoutes) listArtifacts(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	if !validID(w, sessionID) {
		return
	}
	items, err := a.store.Artifacts(r.Context(), sessionID)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, nonnil(items))
}

func (a *artifactRoutes) getArtifact(w http.ResponseWriter, r *http.Request) {
	sessionID, id := r.PathValue("id"), r.PathValue("artifact")
	if !validID(w, sessionID) || !validID(w, id) {
		return
	}
	item, err := a.store.Artifact(r.Context(), sessionID, id)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (a *artifactRoutes) artifactBytes(thumbnail bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sessionID, id := r.PathValue("id"), r.PathValue("artifact")
		if !validID(w, sessionID) || !validID(w, id) {
			return
		}
		if thumbnail && r.URL.RawQuery != "" && a.timedThumbnail(w, r, sessionID, id) {
			return
		}
		if !thumbnail && a.serveArtifactStream(w, r, sessionID, id) {
			return
		}
		// Revalidate against live, session-scoped metadata before fetching a
		// potentially large blob. Timed frames use their own decoder cache.
		if r.Header.Get("If-None-Match") != "" && r.Header.Get("If-Match") == "" && r.Header.Get("If-Unmodified-Since") == "" {
			item, err := a.store.Artifact(r.Context(), sessionID, id)
			if err != nil {
				a.fail(w, r, err)
				return
			}
			if item.Status == artifactsdata.ArtifactDeleted {
				writeError(w, http.StatusGone, "artifact deleted")
				return
			}
			if tag := artifactTag(item, thumbnail); tag != "" && mediaUnchanged(r, tag) {
				artifactHeaders(w, r, item, thumbnail, tag)
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		item, data, err := a.store.ArtifactContent(r.Context(), sessionID, id, thumbnail)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		if item.Status == artifactsdata.ArtifactDeleted {
			writeError(w, http.StatusGone, "artifact deleted")
			return
		}
		serveArtifactBytes(w, r, item, thumbnail, data)
	}
}

func artifactTag(item artifactsdata.Artifact, thumbnail bool) string {
	if thumbnail {
		if !item.HasThumbnail {
			return ""
		}
		return fmt.Sprintf(`"thumbnail-%s"`, item.ID)
	}
	switch item.MediaType {
	case "image/png", "image/jpeg":
		return fmt.Sprintf(`"image-%s"`, item.ID)
	case "text/plain", "text/markdown":
		if !item.ModifiedAt.IsZero() {
			return fmt.Sprintf(`"text-%s-%d"`, item.ID, item.ModifiedAt.UnixNano())
		}
	}
	return ""
}

func serveArtifactBytes(w http.ResponseWriter, r *http.Request, item artifactsdata.Artifact, thumbnail bool, data []byte) {
	tag := artifactTag(item, thumbnail)
	if tag == "" {
		tag = fmt.Sprintf(`"%x"`, sha256.Sum256(data))
	}
	artifactHeaders(w, r, item, thumbnail, tag)
	http.ServeContent(w, r, item.Name, item.ModifiedAt, bytes.NewReader(data))
}

func artifactHeaders(w http.ResponseWriter, r *http.Request, item artifactsdata.Artifact, thumbnail bool, etag string) {
	mediaType, disposal := item.MediaType, "inline"
	if thumbnail {
		mediaType = "image/png"
	} else if r.URL.Query().Get("download") == "1" || artifactsdata.CardKind(mediaType) == "file" && !strings.HasPrefix(mediaType, "text/") && mediaType != "application/pdf" {
		disposal = "attachment"
	}
	if strings.HasPrefix(mediaType, "text/") {
		mediaType = "text/plain; charset=utf-8"
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposal, map[string]string{"filename": item.Name}))
	w.Header().Set("ETag", etag)
	cache := revalidateMedia
	// A time lookup can fall back to the stored cover and later succeed.
	if (item.MediaType == "image/png" || item.MediaType == "image/jpeg" || item.MediaType == artifactsdata.VideoMediaType || strings.HasPrefix(item.MediaType, "audio/")) && !(thumbnail && r.URL.Query().Has("time")) {
		cache = immutableMedia
	}
	w.Header().Set("Cache-Control", cache)
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; frame-ancestors 'none'")
}

func (a *artifactRoutes) deleteArtifact(w http.ResponseWriter, r *http.Request) {
	sessionID, id := r.PathValue("id"), r.PathValue("artifact")
	if !validID(w, sessionID) || !validID(w, id) {
		return
	}
	if err := a.store.DeleteArtifact(r.Context(), sessionID, id); err != nil {
		a.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
