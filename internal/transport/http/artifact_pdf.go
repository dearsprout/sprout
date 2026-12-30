package http

import (
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"

	"context"
	"errors"
	documentpdf "github.com/dearsprout/sprout/internal/features/artifacts/pdf"

	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

func pdfAvailable(exporter DocumentExporter) bool {
	if live, ok := exporter.(interface{ Available() bool }); ok {
		return live.Available()
	}
	return exporter != nil
}

func (a *artifactRoutes) exportArtifactPDF(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeError(w, http.StatusMethodNotAllowed, "use GET to export a PDF")
		return
	}
	sessionID, id := r.PathValue("id"), r.PathValue("artifact")
	if !validID(w, sessionID) || !validID(w, id) {
		return
	}
	ctx := r.Context()
	item, err := a.store.Artifact(ctx, sessionID, id)
	if err != nil {
		a.failArtifactPDF(w, r, err)
		return
	}
	if item.Status == artifactsdata.ArtifactDeleted {
		writeError(w, http.StatusGone, "artifact deleted")
		return
	}
	if err := documentpdf.CheckSource(item.MediaType, item.Size); err != nil {
		a.failArtifactPDF(w, r, err)
		return
	}
	if !pdfAvailable(a.artifactPDF) {
		writeError(w, http.StatusServiceUnavailable, "PDF export unavailable")
		return
	}
	item, source, err := a.store.ArtifactContent(ctx, sessionID, id, false)
	if err != nil {
		a.failArtifactPDF(w, r, err)
		return
	}
	if item.Status == artifactsdata.ArtifactDeleted {
		writeError(w, http.StatusGone, "artifact deleted")
		return
	}
	pdf, err := a.artifactPDF.Export(ctx, item.MediaType, source)
	if err != nil {
		a.failArtifactPDF(w, r, err)
		return
	}
	name := strings.TrimSuffix(item.Name, path.Ext(item.Name))
	if strings.TrimSpace(name) == "" {
		name = "document"
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name + ".pdf"}))
	w.Header().Set("Content-Length", strconv.Itoa(len(pdf)))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; frame-ancestors 'none'")
	_, _ = w.Write(pdf)
}

func (a *httpCore) failArtifactPDF(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, documentpdf.ErrTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, err.Error())
	case errors.Is(err, documentpdf.ErrUnsupported):
		writeError(w, http.StatusUnsupportedMediaType, err.Error())
	case errors.Is(err, documentpdf.ErrInvalidText):
		writeError(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, documentpdf.ErrBusy):
		w.Header().Set("Retry-After", "2")
		writeError(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, context.Canceled):
		writeError(w, http.StatusServiceUnavailable, "PDF export interrupted")
	case errors.Is(err, documentpdf.ErrUnavailable):
		a.logger.WarnContext(r.Context(), "PDF rendering failed", telemetry.FailureAt("pdf.render", err))
		writeError(w, http.StatusServiceUnavailable, "PDF export unavailable")
	default:
		a.fail(w, r, err)
	}
}
