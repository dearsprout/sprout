package http

import (
	fileexec "github.com/dearsprout/sprout/internal/adapters/exec/files"

	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	documentpdf "github.com/dearsprout/sprout/internal/features/artifacts/pdf"
	"github.com/dearsprout/sprout/internal/features/identity"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fsPDFPrinter struct{}

func (fsPDFPrinter) PrintPDF(ctx context.Context, html string, out io.Writer) error {
	_, err := io.WriteString(out, "%PDF-1.7\n"+html+"\n%%EOF")
	return err
}

type fsHarness struct {
	t    *testing.T
	app  *httptest.Server
	svc  workspacefs.Service
	root string
}

func newFSHarness(t *testing.T) *fsHarness {
	t.Helper()
	root, home, private := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "SOUL.md"), []byte("persona"), 0600); err != nil {
		t.Fatal(err)
	}
	docs := identity.NewDocuments(home)
	svc, err := fileexec.Open(root, private, docs)
	if err != nil {
		t.Fatal(err)
	}
	app := httptest.NewServer(newTestServer(&stubStore{}, Config{WorkspaceFS: svc, Identity: docs, ArtifactPDF: documentpdf.New(fsPDFPrinter{})}))
	t.Cleanup(func() { app.Close(); svc.Close() })
	return &fsHarness{t, app, svc, root}
}
func (h *fsHarness) call(method, route string, input any, status int) []byte {
	h.t.Helper()
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			h.t.Fatal(err)
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, h.app.URL+"/api/v1/"+route, body)
	if err != nil {
		h.t.Fatal(err)
	}
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := h.app.Client().Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		h.t.Fatal(err)
	}
	if res.StatusCode != status {
		h.t.Fatalf("%s %s: %d want %d: %s", method, route, res.StatusCode, status, data)
	}
	return data
}
func (h *fsHarness) post(route string, input any, status int) []byte {
	return h.call("POST", "fs/"+route, input, status)
}
func TestWorkspaceFSHTTPRoutes(t *testing.T) {
	h := newFSHarness(t)
	caps := h.call("GET", "fs/capabilities", nil, 200)
	if !bytes.Contains(caps, []byte(`"workspaceFiles":true`)) {
		t.Fatal(string(caps))
	}
	if err := os.MkdirAll(filepath.Join(h.root, "workspace/your_files/nested"), 0700); err != nil {
		t.Fatal(err)
	}
	h.post("write", map[string]any{"path": "workspace/your_files/nested/one.md", "text": "# Title\nhello"}, 200)
	data := h.post("list", map[string]string{"path": "workspace/your_files/nested"}, 200)
	if !bytes.Contains(data, []byte(`"one.md"`)) {
		t.Fatal(string(data))
	}
	h.post("stat", map[string]string{"path": "workspace/your_files/nested/one.md"}, 200)
	read := h.post("read", map[string]any{"path": "workspace/your_files/nested/one.md", "offset": 2, "len": 5}, 200)
	if !bytes.Contains(read, []byte(`"text":"Title"`)) {
		t.Fatal(string(read))
	}
	pdf := h.post("export", map[string]string{"path": "workspace/your_files/nested/one.md", "format": "pdf"}, 200)
	if !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Fatal("missing PDF")
	}
	h.post("rename", map[string]any{"source": "workspace/your_files/nested/one.md", "destination": "workspace/your_files/two.md", "createParent": true}, 200)
	data = h.call("GET", "fs/raw/workspace/your_files/two.md", nil, 200)
	if !bytes.Contains(data, []byte("hello")) {
		t.Fatal(string(data))
	}
	req, _ := http.NewRequest("GET", h.app.URL+"/api/v1/fs/raw/workspace/your_files/two.md", nil)
	req.Header.Set("Range", "bytes=2-6")
	res, err := h.app.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 206 || string(body) != "Title" || res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	req.Header.Set("Range", "bytes=999999-1000000")
	res, err = h.app.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 416 {
		t.Fatal(res.StatusCode)
	}
	var imageData bytes.Buffer
	if err = png.Encode(&imageData, image.NewNRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(h.root, "workspace/user/picture.png"), imageData.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	thumb := h.call("GET", "fs/thumbnail/workspace/user/picture.png", nil, 200)
	if _, err = png.Decode(bytes.NewReader(thumb)); err != nil {
		t.Fatal(err)
	}
	h.post("delete", map[string]any{"path": "workspace/your_files/two.md"}, 200)
	h.call("GET", "fs/raw/workspace/your_files/two.md", nil, 404)
}
func TestWorkspaceFSHTTPPersonaAndValidation(t *testing.T) {
	h := newFSHarness(t)
	var persona workspacefs.ReadResult
	if err := json.Unmarshal(h.post("read", map[string]string{"path": "SOUL.md"}, 200), &persona); err != nil {
		t.Fatal(err)
	}
	h.post("write", map[string]any{"path": "SOUL.md", "text": "new persona", "overwrite": true, "version": persona.Version}, 200)
	h.post("write", map[string]any{"path": "SOUL.md", "text": "stale persona", "overwrite": true, "version": persona.Version}, 409)
	if data := h.call("GET", "fs/raw/SOUL.md", nil, 200); string(data) != "new persona" {
		t.Fatal(string(data))
	}
	for _, test := range []struct {
		route  string
		q      any
		status int
	}{
		{"read", map[string]any{"path": "../outside"}, 403}, {"read", map[string]any{"path": "/etc/passwd"}, 400},
		{"write", map[string]any{"path": "x", "text": "x", "dataBase64": "eA=="}, 400},
		{"write", map[string]any{"path": "x", "dataBase64": "not-base64"}, 400},
		{"write", map[string]any{"path": "transcripts/x", "text": "x"}, 403},
		{"write", map[string]any{"path": "SOUL.md", "text": "x", "overwrite": true}, 400},
		{"list", map[string]any{"name": map[string]string{"contains": ""}}, 400},
		{"read", map[string]any{"path": "x", "len": -1}, 400}, {"delete", map[string]any{"path": "."}, 403},
		{"export", map[string]string{"path": "SOUL.md", "format": "docx"}, 415},
	} {
		t.Run(fmt.Sprintf("%s/%d/%v", test.route, test.status, test.q), func(t *testing.T) { h.post(test.route, test.q, test.status) })
	}
	req, _ := http.NewRequest("POST", h.app.URL+"/api/v1/fs/list", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.invalid")
	res, err := h.app.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatal("cross origin accepted")
	}
	req, _ = http.NewRequest("POST", h.app.URL+"/api/v1/fs/write", strings.NewReader(`{"path":"x","text":"x"} {}`))
	req.Header.Set("Content-Type", "application/json")
	res, err = h.app.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 400 {
		t.Fatal(res.StatusCode)
	}
	h.call("GET", "fs/upload", nil, 405)
}
func TestWorkspaceFSHTTPUpload(t *testing.T) {
	h := newFSHarness(t)
	upload := func(id, body string, status int) []byte {
		t.Helper()
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		_ = w.WriteField("pipeline", "workspace")
		_ = w.WriteField("localIdentifier", id)
		part, err := w.CreateFormFile("file", "upload.txt")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(part, body)
		_ = w.Close()
		req, _ := http.NewRequest("POST", h.app.URL+"/api/v1/fs/upload", &buf)
		req.Header.Set("Content-Type", w.FormDataContentType())
		res, err := h.app.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != status {
			t.Fatalf("%d %s", res.StatusCode, data)
		}
		return data
	}
	upload("first", "content", 201)
	upload("first", "content", 200)
	upload("first", "other", 409)
	h.post("delete", map[string]string{"path": "workspace/user/upload.txt"}, 200)
	if data := upload("first", "content", 200); !bytes.Contains(data, []byte(`"status":"deleted"`)) {
		t.Fatal(string(data))
	}
	h.post("stat", map[string]string{"path": "workspace/user/upload.txt"}, 404)
}
func TestWorkspaceFSHTTPSubscribeAndIsolation(t *testing.T) {
	h := newFSHarness(t)
	other := newFSHarness(t)
	var sub workspacefs.Subscription
	json.Unmarshal(h.post("events", map[string]any{"add": []string{"workspace/user"}}, 200), &sub)
	other.call("GET", "fs/events?connId="+sub.ConnID, nil, 404)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", h.app.URL+"/api/v1/fs/events?connId="+sub.ConnID, nil)
	req.Header.Set("Last-Event-ID", sub.EventCursor)
	res, err := h.app.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatal(res.Header)
	}
	h.post("write", map[string]string{"path": "workspace/user/a.txt", "text": "event"}, 200)
	scanner := bufio.NewScanner(res.Body)
	found := false
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") {
			var event workspacefs.Event
			if err = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event); err != nil {
				t.Fatal(err)
			}
			if event.Path == "workspace/user/a.txt" {
				found = true
				break
			}
		}
	}
	if !found {
		t.Fatalf("no event: %v", scanner.Err())
	}
	res.Body.Close()
	req, _ = http.NewRequestWithContext(ctx, "GET", h.app.URL+"/api/v1/fs/events?connId="+sub.ConnID, nil)
	req.Header.Set("Last-Event-ID", "old-instance:1")
	res, err = h.app.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	scanner = bufio.NewScanner(res.Body)
	found = false
	for scanner.Scan() {
		if strings.Contains(scanner.Text(), `"refreshRequired":true`) {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("no resync")
	}
}
