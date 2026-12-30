package http

import (
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"

	"context"
	"encoding/json"
	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
	documentpdf "github.com/dearsprout/sprout/internal/features/artifacts/pdf"

	"github.com/dearsprout/sprout/internal/features/identity"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type personaTestPrinter struct{ html string }

func (p *personaTestPrinter) PrintPDF(_ context.Context, html string, output io.Writer) error {
	p.html = html
	_, err := io.WriteString(output, "%PDF-1.7\n%%EOF\n")
	return err
}

func TestPersonaDocumentRoutes(t *testing.T) {
	docs := identity.NewDocuments(t.TempDir())
	printer := &personaTestPrinter{}
	handler := newTestServer(nil, Config{Identity: docs, ArtifactPDF: documentpdf.New(printer)})
	do := func(handler http.Handler, method, suffix, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost/api/v1/assistant/persona/documents/"+suffix, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("%s %s = %d, want %d: %s", method, suffix, response.Code, status, response.Body)
		}
		return response
	}
	read := func(resp *httptest.ResponseRecorder) personaDocumentView {
		t.Helper()
		var doc personaDocumentView
		if err := json.Unmarshal(resp.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	save := func(markdown, version string) string {
		t.Helper()
		body, err := json.Marshal(map[string]string{"markdown": markdown, "version": version})
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	for _, route := range []string{"unknown", "unknown/raw", "unknown/pdf", "%2Fetc%2Fpasswd"} {
		do(handler, http.MethodGet, route, "", http.StatusNotFound)
	}
	do(handler, http.MethodPut, "unknown", save("test", "missing"), http.StatusNotFound)
	for _, test := range []struct{ id, filename, markdown string }{
		{"identity", "IDENTITY.md", "---\nname: 青芽\n---\n# 昵称"},
		{"soul", "SOUL.md", "# 语气\n\n<!-- hidden marker -->"},
		{"user", "USER.md", "# 用户速览"},
		{"memory", "MEMORY.md", ""},
		{"agents", "AGENTS.md", "# 工作约定\n先核对行数"},
	} {
		missing := read(do(handler, http.MethodGet, test.id, "", http.StatusOK))
		if missing.Exists || !missing.Editable || missing.Filename != test.filename || missing.PDFAvailable {
			t.Fatalf("unexpected empty view: %+v", missing)
		}
		do(handler, http.MethodGet, test.id+"/raw", "", http.StatusNotFound)
		do(handler, http.MethodGet, test.id+"/pdf", "", http.StatusNotFound)
		result := read(do(handler, http.MethodPut, test.id, save(test.markdown, missing.Version), http.StatusOK))
		if result.ID != persona.PersonaDocumentID(test.id) || result.Markdown != test.markdown || !result.Exists ||
			result.ModifiedAt == nil || result.PDFAvailable != (test.markdown != "") {
			t.Fatalf("unexpected saved view: %+v", result)
		}
		raw := do(handler, http.MethodGet, test.id+"/raw", "", http.StatusOK)
		if raw.Body.String() != test.markdown || raw.Header().Get("Content-Disposition") != "attachment; filename="+test.filename ||
			raw.Header().Get("Content-Type") != "text/markdown; charset=utf-8" {
			t.Fatalf("invalid Markdown download: %q %v", raw.Body.String(), raw.Header())
		}
		profile := read(do(handler, http.MethodGet, test.id, "", http.StatusOK))
		if profile.Version != result.Version {
			t.Fatal("version changed after a read")
		}
		conflict := do(handler, http.MethodPut, test.id, save("stale", missing.Version), http.StatusConflict)
		if !strings.Contains(conflict.Body.String(), `"code":"document_changed"`) {
			t.Fatalf("wrong conflict code: %s", conflict.Body)
		}
	}
	pdf := do(handler, http.MethodGet, "soul/pdf", "", http.StatusOK)
	if pdf.Header().Get("Content-Disposition") != "attachment; filename=SOUL.pdf" ||
		!strings.Contains(printer.html, "语气") || strings.Contains(printer.html, "hidden marker") {
		t.Fatalf("unexpected PDF export headers or content: %v %q", pdf.Header(), printer.html)
	}
	do(newTestServer(nil, Config{Identity: docs}), http.MethodGet, "soul/pdf", "", http.StatusServiceUnavailable)
	do(handler, http.MethodGet, "memory/pdf", "", http.StatusUnprocessableEntity)
	memory := read(do(handler, http.MethodGet, "memory", "", http.StatusOK))
	longMemory := strings.Repeat("m", artifactsdata.MaxWorkspaceTextBytes+1)
	longDoc := read(do(handler, http.MethodPut, "memory", save(longMemory, memory.Version), http.StatusOK))
	if longDoc.PDFAvailable || longDoc.Markdown != longMemory {
		t.Fatal("large Markdown should remain available as an original document")
	}
	do(handler, http.MethodGet, "memory/pdf", "", http.StatusRequestEntityTooLarge)
	for _, body := range []string{`{"markdown":""}`, `{"version":"one"}`, `{"markdown":null,"version":"one"}`, "{\"markdown\":\"\xff\",\"version\":\"one\"}"} {
		do(handler, http.MethodPut, "identity", body, http.StatusBadRequest)
	}
}
