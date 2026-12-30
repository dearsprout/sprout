package http

import (
	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	"encoding/json"
	"errors"
	documentpdf "github.com/dearsprout/sprout/internal/features/artifacts/pdf"
	persona "github.com/dearsprout/sprout/internal/features/identity/api"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"
)

type personaDocumentView struct {
	persona.PersonaDocument
	PDFAvailable bool `json:"pdfAvailable"`
}

func (a *identityRoutes) presentPersonaDocument(document persona.PersonaDocument) personaDocumentView {
	return personaDocumentView{
		PersonaDocument: document,
		PDFAvailable: pdfAvailable(a.artifactPDF) && document.Exists && document.Markdown != "" &&
			documentpdf.CheckSource("text/markdown", len(document.Markdown)) == nil,
	}
}

func (a *identityRoutes) registerPersonaDocuments(mux *http.ServeMux) {
	const route = "/api/v1/assistant/persona/documents/{id}"
	mux.HandleFunc("GET "+route, a.personaDocument)
	mux.HandleFunc("PUT "+route, a.savePersonaDocument)
	mux.HandleFunc("GET "+route+"/raw", a.personaDocumentRaw)
	mux.HandleFunc("GET "+route+"/pdf", a.personaDocumentPDF)
}

func (a *identityRoutes) personaDocument(w http.ResponseWriter, r *http.Request) {
	document, err := a.identity.ReadPersonaDocument(persona.PersonaDocumentID(r.PathValue("id")))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, a.presentPersonaDocument(document))
}

type personaMarkdownInput string

func (m *personaMarkdownInput) UnmarshalJSON(raw []byte) error {
	// The JSON decoder otherwise replaces invalid UTF-8 inside quoted text.
	if !utf8.Valid(raw) {
		return errors.New("invalid UTF-8")
	}
	return json.Unmarshal(raw, (*string)(m))
}

func (a *identityRoutes) savePersonaDocument(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Markdown *personaMarkdownInput `json:"markdown"`
		Version  string                `json:"version"`
	}
	if !readJSON(w, r, &input) {
		return
	}
	if input.Markdown == nil {
		writeError(w, http.StatusBadRequest, "document markdown is required")
		return
	}
	id := persona.PersonaDocumentID(r.PathValue("id"))
	document, err := a.identity.SavePersonaDocument(id, string(*input.Markdown), input.Version)
	if errors.Is(err, persona.ErrPersonaDocumentChanged) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, a.presentPersonaDocument(document))
}

func (a *identityRoutes) downloadablePersonaDocument(w http.ResponseWriter, r *http.Request) (persona.PersonaDocument, bool) {
	document, err := a.identity.ReadPersonaDocument(persona.PersonaDocumentID(r.PathValue("id")))
	if err == nil && !document.Exists {
		err = recorderr.ErrNotFound
	}
	if err != nil {
		a.fail(w, r, err)
		return persona.PersonaDocument{}, false
	}
	return document, true
}

func (a *identityRoutes) personaDocumentRaw(w http.ResponseWriter, r *http.Request) {
	document, ok := a.downloadablePersonaDocument(w, r)
	if !ok {
		return
	}
	sendPersonaDocument(w, document.Filename, "text/markdown; charset=utf-8", []byte(document.Markdown))
}

func (a *identityRoutes) personaDocumentPDF(w http.ResponseWriter, r *http.Request) {
	document, ok := a.downloadablePersonaDocument(w, r)
	if !ok {
		return
	}
	if !pdfAvailable(a.artifactPDF) {
		writeError(w, http.StatusServiceUnavailable, "PDF export unavailable")
		return
	}
	if document.Markdown == "" {
		writeError(w, http.StatusUnprocessableEntity, "document is empty")
		return
	}
	pdf, err := a.artifactPDF.Export(r.Context(), "text/markdown", []byte(document.Markdown))
	if err != nil {
		a.failArtifactPDF(w, r, err)
		return
	}
	sendPersonaDocument(w, strings.TrimSuffix(document.Filename, ".md")+".pdf", "application/pdf", pdf)
}

func sendPersonaDocument(w http.ResponseWriter, filename, mediaType string, contents []byte) {
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	w.Header().Set("Content-Length", strconv.Itoa(len(contents)))
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; frame-ancestors 'none'")
	_, _ = w.Write(contents)
}
