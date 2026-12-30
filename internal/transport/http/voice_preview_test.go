package http

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	voicecatalog "github.com/dearsprout/sprout/internal/features/voice/catalog"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestVoicePreviewHTTP(t *testing.T) {
	home := t.TempDir()
	service := voicecatalog.NewVoices(home)
	srv := httptest.NewServer(newTestServer(&stubStore{}, Config{Voices: service}))
	defer srv.Close()
	const (
		catalogPath = "/api/v1/voice/catalog"
		previewPath = catalogPath + "/bright/preview"
	)
	call := func(method, path string, headers map[string]string, status int) (http.Header, []byte) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		response, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		content, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != status {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, response.StatusCode, status, content)
		}
		return response.Header, content
	}
	call(http.MethodGet, previewPath, nil, http.StatusServiceUnavailable)

	sample, err := os.ReadFile("../../features/voice/catalog/testdata/voice-preview.mp3")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "voices", "previews")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "operator-sample.mp3")
	if err := os.WriteFile(file, sample, 0600); err != nil {
		t.Fatal(err)
	}
	catalogFile := filepath.Join(home, "voices", "catalog.json")
	if err := os.WriteFile(catalogFile, []byte(`{
		"defaultVoiceId":"quiet",
		"voices":[
			{"id":"quiet","name":"Quiet"},
			{"id":"bright","name":"Bright","previewFile":"operator-sample.mp3"}
		]
	}`), 0600); err != nil {
		t.Fatal(err)
	}
	before := service.Current()
	_, raw := call(http.MethodGet, catalogPath, nil, http.StatusOK)
	var catalog voicecatalog.VoiceCatalog
	if err := json.Unmarshal(raw, &catalog); err != nil {
		t.Fatal(err)
	}
	if catalog.Current.VoiceID != "quiet" || len(catalog.Voices) != 2 ||
		catalog.Voices[0].Preview != nil || catalog.Voices[1].Preview == nil ||
		catalog.Voices[1].Preview.URL != previewPath || catalog.Voices[1].Preview.MediaType != "audio/mpeg" ||
		bytes.Contains(raw, []byte("operator-sample.mp3")) || bytes.Contains(raw, []byte("previewFile")) {
		t.Fatalf("catalog preview = %s", raw)
	}

	header, data := call(http.MethodGet, previewPath, nil, http.StatusOK)
	etag := fmt.Sprintf("\"%x\"", sha256.Sum256(sample))
	if !bytes.Equal(data, sample) || header.Get("Content-Type") != "audio/mpeg" ||
		header.Get("ETag") != etag || header.Get("Cross-Origin-Resource-Policy") != "same-origin" ||
		header.Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("sample response = %v, %d bytes", header, len(data))
	}
	header, data = call(http.MethodHead, previewPath, nil, http.StatusOK)
	if len(data) != 0 || header.Get("ETag") != etag || header.Get("Content-Length") != strconv.Itoa(len(sample)) ||
		header.Get("Accept-Ranges") != "bytes" {
		t.Fatalf("sample HEAD = %v, %d bytes", header, len(data))
	}
	header, data = call(http.MethodGet, previewPath, map[string]string{"Range": "bytes=32-65"}, http.StatusPartialContent)
	if !bytes.Equal(data, sample[32:66]) || header.Get("Content-Range") != fmt.Sprintf("bytes 32-65/%d", len(sample)) {
		t.Fatalf("sample Range = %v, %d bytes", header, len(data))
	}
	call(http.MethodGet, previewPath, map[string]string{"If-None-Match": etag}, http.StatusNotModified)
	call(http.MethodGet, previewPath, map[string]string{"Range": "bytes=99999999-"}, http.StatusRequestedRangeNotSatisfiable)
	call(http.MethodGet, catalogPath+"/quiet/preview", nil, http.StatusNotFound)
	call(http.MethodGet, catalogPath+"/unknown/preview", nil, http.StatusNotFound)
	call(http.MethodGet, catalogPath+"/%21/preview", nil, http.StatusBadRequest)
	if got := service.Current(); got != before {
		t.Fatalf("preview changed selected voice: %+v => %+v", before, got)
	}
	if _, err := os.Stat(filepath.Join(home, "user", "voice.json")); !os.IsNotExist(err) {
		t.Fatalf("preview wrote a voice preference: %v", err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	_, data = call(http.MethodGet, catalogPath, nil, http.StatusOK)
	if strings.Contains(string(data), "\"preview\":") {
		t.Fatalf("missing sample was advertised again: %s", data)
	}
	call(http.MethodGet, previewPath, nil, http.StatusNotFound)
	if err := os.WriteFile(catalogFile, []byte(`{"voices":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	call(http.MethodGet, previewPath, nil, http.StatusServiceUnavailable)
}
