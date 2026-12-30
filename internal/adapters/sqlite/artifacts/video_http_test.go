package artifacts_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/exec/video"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestVideoArtifactHTTP(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Video HTTP"})
	sqltest.Require(t, err)
	foreign, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Other"})
	sqltest.Require(t, err)
	var frameCalls atomic.Int32
	s.Rules.VideoFrame = func(ctx context.Context, data []byte, seconds float64) ([]byte, error) {
		frameCalls.Add(1)
		if seconds == .2 {
			return nil, video.ErrUnavailable
		}
		if video.Available {
			return video.ThumbnailAt(ctx, data, seconds)
		}
		return avatarRaster(t, 20), nil
	}
	app := httptest.NewServer(server.New(s, server.Config{VideoGeneration: func() bool { return true }}))
	defer app.Close()
	base := app.URL + "/api/v1/sessions/" + session.ID + "/artifacts"
	capabilities := app.URL + "/api/v1/artifacts/capabilities"
	request := func(method, url string, body io.Reader, headers map[string]string, want int) (http.Header, []byte) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, url, body)
		sqltest.Require(t, err)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w, err := app.Client().Do(req)
		sqltest.Require(t, err)
		defer w.Body.Close()
		result, err := io.ReadAll(w.Body)
		sqltest.Require(t, err)
		if w.StatusCode != want {
			t.Fatalf("%s %s = %d, want %d [%q]", method, url, w.StatusCode, want, result)
		}
		return w.Header, result
	}
	_, capabilityBody := request(http.MethodGet, capabilities, nil, nil, 200)
	var capability struct {
		Video struct {
			ImportAvailable      bool `json:"importAvailable"`
			GenerationConfigured bool `json:"generationConfigured"`
		} `json:"video"`
	}
	sqltest.Require(t, json.Unmarshal(capabilityBody, &capability))
	if !capability.Video.ImportAvailable || !capability.Video.GenerationConfigured {
		t.Fatalf("video capability = %s", capabilityBody)
	}

	var cover bytes.Buffer
	sqltest.Require(t, png.Encode(&cover, image.NewGray(image.Rect(0, 0, 405, 720))))
	content := videoFixture(t)
	upload := func(caption string, status int) []byte {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		sqltest.Require(t, form.WriteField("requestId", "http-upload"))
		sqltest.Require(t, form.WriteField("attachToChat", "true"))
		sqltest.Require(t, form.WriteField("caption", caption))
		file, err := form.CreateFormFile("file", "Clip.mp4")
		sqltest.Require(t, err)
		_, err = file.Write(content)
		sqltest.Require(t, err)
		thumbnail, err := form.CreateFormFile("thumbnail", "Cover.png")
		sqltest.Require(t, err)
		_, err = thumbnail.Write(cover.Bytes())
		sqltest.Require(t, err)
		sqltest.Require(t, form.Close())
		_, data := request(http.MethodPost, base+"/videos", &body, map[string]string{"Content-Type": form.FormDataContentType()}, status)
		return data
	}
	var item, repeat artifactsdata.VideoImportResult
	sqltest.Require(t, json.Unmarshal(upload("Test clip", 201), &item))
	sqltest.Require(t, json.Unmarshal(upload(" Test clip ", 200), &repeat))
	if item != repeat || item.MessageID == "" || !item.Artifact.HasThumbnail ||
		item.Artifact.Width != 16 || item.Artifact.Height != 16 || item.Artifact.DurationMS != 400 {
		t.Fatalf("video upload=%+v replay=%+v", item, repeat)
	}
	upload("Changed caption", 409)
	artifactURL := base + "/" + item.Artifact.ID
	for _, url := range []string{base, artifactURL} {
		_, raw := request(http.MethodGet, url, nil, nil, 200)
		for _, field := range []string{`"width":16`, `"height":16`, `"durationMs":400`} {
			if !bytes.Contains(raw, []byte(field)) {
				t.Fatalf("%s: missing %s in %s", url, field, raw)
			}
		}
	}
	original := artifactURL + "/content"
	header, data := request(http.MethodHead, original, nil, nil, 200)
	const immutable = "private, max-age=31536000, immutable"
	etag := header.Get("ETag")
	if header.Get("Cache-Control") != immutable {
		t.Fatal(header)
	}
	if len(data) != 0 || etag == "" || header.Get("Content-Type") != "video/mp4" ||
		header.Get("Content-Length") != strconv.Itoa(len(content)) || header.Get("Accept-Ranges") != "bytes" {
		t.Fatalf("video HEAD=%v %d bytes", header, len(data))
	}
	request(http.MethodGet, original, nil, map[string]string{"If-None-Match": etag}, 304)
	rangeEnd := (256 << 10) + 1
	header, data = request(http.MethodGet, original, nil, map[string]string{"Range": fmt.Sprintf("bytes=13-%d", rangeEnd), "If-Range": etag}, 206)
	if !bytes.Equal(data, content[13:rangeEnd+1]) ||
		header.Get("Content-Range") != fmt.Sprintf("bytes 13-%d/%d", rangeEnd, len(content)) {
		t.Fatalf("video Range=%v %d bytes", header, len(data))
	}
	header, _ = request(http.MethodGet, original, nil, map[string]string{"Range": "bytes=999999999-"}, 416)
	if header.Get("Content-Range") != fmt.Sprintf("bytes */%d", len(content)) {
		t.Fatalf("invalid range=%v", header)
	}
	header, data = request(http.MethodGet, original+"?download=1", nil, nil, 200)
	if !strings.HasPrefix(header.Get("Content-Disposition"), "attachment;") || !bytes.Equal(data, content) {
		t.Fatal("video download changed original bytes")
	}
	header, data = request(http.MethodGet, artifactURL+"/thumbnail", nil, nil, 200)
	if header.Get("Content-Type") != "image/png" || !bytes.Equal(data, cover.Bytes()) {
		t.Fatal("video thumbnail changed original bytes")
	}
	coverTag := header.Get("ETag")
	if header.Get("Cache-Control") != immutable || coverTag == "" {
		t.Fatal(header)
	}
	request(http.MethodGet, artifactURL+"/thumbnail", nil, map[string]string{"If-None-Match": coverTag}, 304)
	timed := artifactURL + "/thumbnail?time="
	header, data = request(http.MethodGet, timed+"0.3", nil, nil, 200)
	frameTag := header.Get("ETag")
	if frameTag == "" || frameTag == coverTag || header.Get("Content-Type") != "image/png" || header.Get("Cache-Control") != "private, no-cache" || len(data) > 1<<20 {
		t.Fatal("bad timed thumbnail", header)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != 16 || cfg.Height != 16 {
		t.Fatal(cfg, err)
	}
	request(http.MethodGet, timed+"0.3", nil, map[string]string{"If-None-Match": frameTag}, 304)
	request(http.MethodHead, timed+"0.3", nil, nil, 200)
	if frameCalls.Load() != 1 {
		t.Fatal("cache miss", frameCalls.Load())
	}
	request(http.MethodGet, timed+"0.4", nil, nil, 200)
	request(http.MethodGet, timed+"0.0", nil, nil, 200)
	for _, invalid := range []string{"", "-0.1", "0.01", "0.5", "0.3&time=0.2", "NaN", "1e-1", "0", "1.", "%2B0.1", "%zz"} {
		request(http.MethodGet, timed+invalid, nil, nil, 400)
	}
	header, data = request(http.MethodGet, timed+"0.2", nil, nil, 200)
	if header.Get("Cache-Control") != "private, no-cache" || header.Get("ETag") != coverTag || !bytes.Equal(data, cover.Bytes()) {
		t.Fatal("failed frame did not fall back to stored cover")
	}
	img, _, err := s.ImportImage(ctx, session.ID, artifactsdata.ImageImport{RequestID: "photo", Name: "still.png", Content: cover.Bytes()})
	sqltest.Require(t, err)
	request(http.MethodGet, base+"/"+img.Artifact.ID+"/thumbnail?time=0.0", nil, nil, 400)
	s.Rules.VideoCover = func(context.Context, []byte) ([]byte, error) { return nil, video.ErrUnavailable }
	bare, _, err := s.ImportVideo(ctx, session.ID, artifactsdata.VideoImport{RequestID: "bare", Name: "bare.mp4", Content: content})
	sqltest.Require(t, err)
	bareURL := base + "/" + bare.Artifact.ID + "/thumbnail"
	request(http.MethodGet, bareURL, nil, nil, 404)
	request(http.MethodGet, bareURL+"?time=0.2", nil, nil, 404)
	request(http.MethodGet, bareURL+"?time=0.3", nil, nil, 200)
	other := app.URL + "/api/v1/sessions/" + foreign.ID + "/artifacts/" + item.Artifact.ID
	request(http.MethodGet, other+"/content", nil, nil, 404)
	request(http.MethodGet, other+"/thumbnail", nil, nil, 404)
	request(http.MethodGet, other+"/thumbnail?time=0.3", nil, nil, 404)
	request(http.MethodDelete, other, nil, nil, 404)
	request(http.MethodDelete, artifactURL, nil, nil, 204)
	request(http.MethodGet, original, nil, map[string]string{"If-None-Match": etag}, 410)
	request(http.MethodGet, artifactURL+"/thumbnail", nil, map[string]string{"If-None-Match": coverTag}, 410)
	request(http.MethodGet, timed+"0.3", nil, nil, 410)
}
