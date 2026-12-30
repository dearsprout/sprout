package http

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAcceptanceFSHTTPUnsafeFiles(t *testing.T) {
	h := newFSHarness(t)
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("external-secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(h.root, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outside, filepath.Join(h.root, "hard.txt")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"alias/outside.txt", "hard.txt"} {
		h.post("read", map[string]any{"path": p}, 403)
		h.call("GET", "fs/raw/"+p, nil, 403)
		h.call("GET", "fs/thumbnail/"+p, nil, 403)
		h.post("export", map[string]any{"path": p, "format": "pdf"}, 403)
	}
	h.post("write", map[string]any{"path": "alias/new.txt", "text": "bad", "createParent": true}, 403)
	// Replacement breaks the hard link; it must never mutate outside content.
	h.post("write", map[string]any{"path": "hard.txt", "text": "replacement", "overwrite": true}, 200)
	data, err := os.ReadFile(outside)
	if err != nil || string(data) != "external-secret" {
		t.Fatalf("outside changed %q %v", data, err)
	}
	h.post("write", map[string]any{"path": "evil.svg", "text": "<svg><script>alert(1)</script></svg>"}, 200)
	h.call("GET", "fs/thumbnail/evil.svg", nil, 415)
	req, _ := http.NewRequest("GET", h.app.URL+"/api/v1/fs/raw/evil.svg", nil)
	res, err := h.app.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if !strings.Contains(res.Header.Get("Content-Disposition"), "attachment") || !strings.Contains(res.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatal(res.Header)
	}
}

func TestAcceptanceFSHTTPBodiesAndRanges(t *testing.T) {
	h := newFSHarness(t)
	h.post("list", map[string]any{"future": true}, 200)
	for _, body := range []string{"null", "[]", `{"limit":"bad"}`, `{} {}`, "{\"path\":\"\xff\"}"} {
		req, _ := http.NewRequest("POST", h.app.URL+"/api/v1/fs/list", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := h.app.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 400 {
			t.Fatalf("body %q status %d", body, res.StatusCode)
		}
	}
	h.post("write", map[string]any{"path": "data.bin", "dataBase64": "AAECAwQF"}, 200)
	for _, tc := range []struct {
		r       string
		status  int
		content []byte
	}{{"bytes=-2", 206, []byte{4, 5}}, {"bytes=6-", 416, nil}, {"bytes=0-0", 206, []byte{0}}} {
		req, _ := http.NewRequest("GET", h.app.URL+"/api/v1/fs/raw/data.bin", nil)
		req.Header.Set("Range", tc.r)
		res, err := h.app.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != tc.status || tc.content != nil && !bytes.Equal(b, tc.content) {
			t.Fatalf("range %s: %d %v", tc.r, res.StatusCode, b)
		}
	}
	req, _ := http.NewRequest("HEAD", h.app.URL+"/api/v1/fs/raw/data.bin", nil)
	res, err := h.app.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || len(b) != 0 || res.Header.Get("Content-Length") != "6" {
		t.Fatalf("HEAD status=%d bytes=%d headers=%v", res.StatusCode, len(b), res.Header)
	}
}

func TestAcceptanceFSHTTPMultipartRejectsDuplicates(t *testing.T) {
	h := newFSHarness(t)
	for _, field := range []string{"file", "pipeline", "path", "unknown"} {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		w.WriteField("pipeline", "workspace")
		w.WriteField("localIdentifier", field)
		w.WriteField("path", "workspace/user/"+field)
		p, _ := w.CreateFormFile("file", "x.txt")
		io.WriteString(p, "x")
		if field == "file" {
			p, _ = w.CreateFormFile("file", "y.txt")
			io.WriteString(p, "y")
		} else {
			w.WriteField(field, "bad")
		}
		w.Close()
		req, _ := http.NewRequest("POST", h.app.URL+"/api/v1/fs/upload", &buf)
		req.Header.Set("Content-Type", w.FormDataContentType())
		res, err := h.app.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 400 {
			t.Fatalf("duplicate %s: %d", field, res.StatusCode)
		}
	}
}

func TestAcceptanceFSHTTPCursorAndSubscriptionMutation(t *testing.T) {
	h := newFSHarness(t)
	var sub workspacefs.Subscription
	if err := json.Unmarshal(h.post("events", map[string]any{"add": []string{"workspace/user"}}, 200), &sub); err != nil {
		t.Fatal(err)
	}
	h.post("events", map[string]any{"connId": sub.ConnID, "reset": true, "remove": []string{"../unsafe"}}, 403)
	got, err := h.svc.Subscribe(workspacefs.SubscribeRequest{ConnID: sub.ConnID})
	if err != nil || len(got.Paths) != 1 {
		t.Fatalf("invalid mutation changed subscription: %+v %v", got, err)
	}
	h.call("GET", "fs/events?connId="+sub.ConnID+"&afterSeq=bad", nil, 400)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", h.app.URL+"/api/v1/fs/events?connId="+sub.ConnID, nil)
	epoch, _, _ := strings.Cut(sub.EventCursor, ":")
	req.Header.Set("Last-Event-ID", fmt.Sprintf("%s:999999", epoch))
	res, err := h.app.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	scanner := bufio.NewScanner(res.Body)
	for scanner.Scan() {
		if strings.HasPrefix(scanner.Text(), "data: ") {
			if !strings.Contains(scanner.Text(), `"refreshRequired":true`) {
				t.Fatal(scanner.Text())
			}
			return
		}
	}
	t.Fatalf("future cursor no refresh: %v", scanner.Err())
}

func TestAcceptanceFSHTTPThumbnailFormats(t *testing.T) {
	h := newFSHarness(t)
	img := image.NewRGBA(image.Rect(0, 0, 640, 320))
	for _, format := range []string{"jpeg", "gif", "png"} {
		var b bytes.Buffer
		var err error
		switch format {
		case "jpeg":
			err = jpeg.Encode(&b, img, nil)
		case "gif":
			err = gif.Encode(&b, img, nil)
		case "png":
			err = png.Encode(&b, img)
		}
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(h.root, "image."+format)
		if err = os.WriteFile(p, b.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		data := h.call("GET", "fs/thumbnail/image."+format, nil, 200)
		cfg, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width > 384 || cfg.Height > 384 {
			t.Fatalf("%s: %+v %v", format, cfg, err)
		}
	}
	webp, err := base64.StdEncoding.DecodeString("UklGRjwAAABXRUJQVlA4IDAAAADQAQCdASoCAAIAAUAmJaACdLoB+AADsAD+8ut//NgVzXPv9//S4P0uD9Lg/9KQAAA=")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(h.root, "image.webp"), webp, 0600); err != nil {
		t.Fatal(err)
	}
	data := h.call("GET", "fs/thumbnail/image.webp", nil, 200)
	if _, err := png.Decode(bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	var capabilities struct {
		Formats []string `json:"thumbnailFormats"`
	}
	if err := json.Unmarshal(h.call("GET", "fs/capabilities", nil, 200), &capabilities); err != nil {
		t.Fatal(err)
	}
	mp4, err := os.ReadFile("../../shared/media/testdata/clip.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(h.root, "clip.mp4"), mp4, 0600); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(capabilities.Formats, "mp4") {
		h.call("GET", "fs/thumbnail/clip.mp4", nil, 503)
		return
	}
	data = h.call("GET", "fs/thumbnail/clip.mp4", nil, 200)
	if _, err := png.Decode(bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
}

func TestAcceptanceFSHTTPExternalWatcherSSE(t *testing.T) {
	h := newFSHarness(t)
	var sub workspacefs.Subscription
	if err := json.Unmarshal(h.post("events", map[string]any{"add": []string{"workspace/your_files"}}, 200), &sub); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	done := make(chan struct{})
	go func() { h.svc.Watch(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	req, _ := http.NewRequestWithContext(ctx, "GET", h.app.URL+"/api/v1/fs/events?connId="+sub.ConnID, nil)
	req.Header.Set("Last-Event-ID", sub.EventCursor)
	res, err := h.app.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if err = os.WriteFile(filepath.Join(h.root, "workspace/your_files/external.txt"), []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(res.Body)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var event workspacefs.Event
		if err = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event); err != nil {
			t.Fatal(err)
		}
		if event.Path != "workspace/your_files/external.txt" {
			continue
		}
		if event.Type != "fs.updated" {
			t.Fatalf("unexpected SSE event: %+v", event)
		}
		replay, _, err := h.svc.Events(sub.ConnID, sub.EventCursor)
		if err != nil {
			t.Fatal(err)
		}
		matches := 0
		for _, other := range replay {
			if other.Path == event.Path {
				matches++
			}
		}
		if matches != 1 {
			t.Fatalf("expected one change, got %+v", replay)
		}
		return
	}
	t.Fatalf("real watcher missing SSE event: %v", scanner.Err())
}
