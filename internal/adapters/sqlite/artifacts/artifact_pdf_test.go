package artifacts_test

import (
	"bytes"
	"context"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/chromium"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	documentpdf "github.com/dearsprout/sprout/internal/features/artifacts/pdf"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestArtifactPDFExport(t *testing.T) {
	s, ctx := sqltest.Database(t)
	owner, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	other, err := s.CreateSession(ctx, chatdata.SessionInput{})
	sqltest.Require(t, err)
	input, err := s.Submit(ctx, workdata.Submission{SessionID: owner.ID, Kind: "chat", Text: "Prepare a fixture document"})
	sqltest.Require(t, err)
	work, err := s.Claim(ctx, "artifact-pdf-fixture", time.Minute)
	sqltest.Require(t, err)
	if work.ID != input.ID {
		t.Fatalf("claimed %s, expected fixture work %s", work.ID, input.ID)
	}
	const source = "# Reading plan\n\nA synthetic document for PDF export.\n\n- 第一章\n- 第二章\n"
	note, err := s.WriteArtifact(ctx, work, artifactsdata.ArtifactWrite{
		Key: recorderr.NewID(), Signature: common.SHA256Hex([]byte("pdf-export-fixture")), Path: "documents/阅读 计划.md",
		MediaType: "text/markdown", Content: []byte(source),
	})
	sqltest.Require(t, err)
	sqltest.Require(t, s.Finish(ctx, work, "The fixture document is ready.", ""))

	const prefix = "/api/v1/sessions/"
	base := prefix + owner.ID + "/artifacts/" + note.ID
	fetch := func(app *httptest.Server, method, route string, want int) (http.Header, []byte) {
		t.Helper()
		reqCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(reqCtx, method, app.URL+route, nil)
		sqltest.Require(t, err)
		res, err := app.Client().Do(req)
		sqltest.Require(t, err)
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		sqltest.Require(t, err)
		if res.StatusCode != want {
			t.Fatalf("%s %s: status=%d, want=%d, body=%q", method, route, res.StatusCode, want, body)
		}
		return res.Header, body
	}
	checkSource := func(app *httptest.Server) {
		t.Helper()
		header, body := fetch(app, http.MethodGet, base+"/content?download=1", http.StatusOK)
		disposition, params, err := mime.ParseMediaType(header.Get("Content-Disposition"))
		sqltest.Require(t, err)
		if string(body) != source || disposition != "attachment" || params["filename"] != note.Name {
			t.Fatalf("original download changed: disposition=%q, filename=%q, body=%q",
				disposition, params["filename"], body)
		}
	}
	// Reserve one connection: data_version changes on commits from the other
	// connections even if an UPDATE writes the same bytes back.
	observer, err := s.Pool.Conn(ctx)
	sqltest.Require(t, err)
	defer observer.Close()
	snapshot := func() string {
		t.Helper()
		var version int
		sqltest.Require(t, observer.QueryRowContext(ctx, "PRAGMA data_version").Scan(&version))
		return fmt.Sprint(version) + string(sqltest.SnapshotRows(t, s, ctx, `SELECT * FROM artifacts WHERE session_id=?1`, owner.ID)) +
			string(sqltest.SnapshotRows(t, s, ctx, `SELECT * FROM session_resources WHERE session_id=?1 AND kind='file'`, owner.ID)) +
			string(sqltest.SnapshotRows(t, s, ctx, `SELECT * FROM artifact_writes WHERE session_id=?1`, owner.ID))
	}
	before := snapshot()
	disabled := httptest.NewServer(server.New(s, server.Config{}))
	defer disabled.Close()
	fetch(disabled, http.MethodGet, base+"/pdf", http.StatusServiceUnavailable)
	checkSource(disabled)

	app := disabled
	if executable := os.Getenv("SPROUT_TEST_CHROMIUM"); executable != "" {
		renderer := documentpdf.New(chromium.New(chromium.Config{Executable: executable}))
		app = httptest.NewServer(server.New(s, server.Config{ArtifactPDF: renderer}))
		defer app.Close()
		for range 2 {
			header, pdf := fetch(app, http.MethodGet, base+"/pdf", http.StatusOK)
			disposition, params, err := mime.ParseMediaType(header.Get("Content-Disposition"))
			sqltest.Require(t, err)
			if header.Get("Content-Type") != "application/pdf" ||
				header.Get("Content-Length") != strconv.Itoa(len(pdf)) ||
				!strings.Contains(header.Get("Cache-Control"), "no-store") ||
				disposition != "attachment" || params["filename"] != "阅读 计划.pdf" {
				t.Fatalf("PDF download headers=%v", header)
			}
			if !bytes.HasPrefix(pdf, []byte("%PDF-")) || !bytes.Contains(pdf, []byte("/Type /Page")) ||
				!bytes.HasSuffix(bytes.TrimSpace(pdf), []byte("%%EOF")) {
				t.Fatal("response is missing PDF header, page, or EOF")
			}
		}
	} else {
		t.Log("Set SPROUT_TEST_CHROMIUM to exercise real PDF rendering")
	}
	checkSource(app)
	if after := snapshot(); after != before {
		t.Fatalf("PDF requests wrote session data:\nbefore %s\nafter  %s", before, after)
	}

	fetch(app, http.MethodGet, prefix+other.ID+"/artifacts/"+note.ID+"/pdf", http.StatusNotFound)
	archive := true
	_, err = s.ChangeSession(ctx, owner.ID, chatdata.SessionChange{Archived: &archive})
	sqltest.Require(t, err)
	fetch(app, http.MethodGet, base+"/pdf", http.StatusNotFound)
	archive = false
	_, err = s.ChangeSession(ctx, owner.ID, chatdata.SessionChange{Archived: &archive})
	sqltest.Require(t, err)
	checkSource(app)
	fetch(app, http.MethodDelete, base, http.StatusNoContent)
	fetch(app, http.MethodGet, base+"/pdf", http.StatusGone)
}
