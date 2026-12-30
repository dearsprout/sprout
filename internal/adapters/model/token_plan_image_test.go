package model

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dearsprout/sprout/internal/shared/media"
)

type resultTransport func(*http.Request) (*http.Response, error)

func (f resultTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTokenPlanImageWire(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 7, 5))); err != nil {
		t.Fatal(err)
	}
	const address = "https://signed.example.org/file?token=private"
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	var downloads, checks atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/v1/services/aigc/multimodal-generation/generation" || r.Header.Get("Authorization") != "Bearer fixture" || r.Header.Get("Idempotency-Key") != "call" {
			t.Error("incorrect request headers or endpoint")
		}
		var req struct {
			Model string
			Input struct {
				Messages []struct {
					Role    string
					Content []map[string]string
				}
			}
			Parameters map[string]any
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if req.Model != "qwen-image-3.0-pro" || !reflect.DeepEqual(req.Parameters, map[string]any{"size": "1024*1024", "n": float64(1), "watermark": false, "prompt_extend": false}) || len(req.Input.Messages) != 1 {
			t.Error("incorrect model, options or message count")
			return
		}
		m := req.Input.Messages[0]
		if m.Role != "user" || len(m.Content) == 0 || !reflect.DeepEqual(m.Content[len(m.Content)-1], map[string]string{"text": "浅色头像"}) {
			t.Error("missing final prompt")
			return
		}
		for _, c := range m.Content[:len(m.Content)-1] {
			if !reflect.DeepEqual(c, map[string]string{"image": dataURL}) {
				t.Error("bad reference")
			}
		}
		value := dataURL
		if len(m.Content) == 4 {
			value = address
		}
		fmt.Fprintf(w, `{"output":{"choices":[{"message":{"content":[{"text":"ignored"},{"image":%q}]}}]}}`, value)
	}))
	defer endpoint.Close()
	cfg := ImageConfig{Protocol: tokenPlanImage, APIKey: "fixture", Model: "qwen-image-3.0-pro", Endpoint: endpoint.URL + "/api/v1/services/aigc/multimodal-generation/generation",
		ScreenPublic: func(_ context.Context, url string, headers map[string]string) error {
			if url != address || headers["Authorization"] != "" {
				t.Error("wrong egress details")
			}
			checks.Add(1)
			return nil
		},
		PublicTransport: resultTransport(func(r *http.Request) (*http.Response, error) {
			if r.Method != "GET" || r.URL.String() != address || r.Header.Get("Authorization") != "" || r.Header.Get("Referer") != "" || r.Header.Get("Cookie") != "" || checks.Load() != 1 {
				t.Error("download credential leak or missing check")
			}
			downloads.Add(1)
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"image/png"}}, Body: io.NopCloser(bytes.NewReader(buf.Bytes()))}, nil
		})}
	c := NewImages(cfg)
	for n := 0; n <= 3; n++ {
		req := media.ImageRequest{Prompt: "浅色头像", Format: "jpeg", Key: "call"}
		if n == 0 {
			req.Format = "png"
		}
		for range n {
			req.References = append(req.References, media.ImageReference{Data: buf.Bytes(), MediaType: "image/png"})
		}
		body, err := c.GenerateImage(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		size, kind, err := image.DecodeConfig(bytes.NewReader(body))
		if err != nil || kind != req.Format || size.Width != 7 || size.Height != 5 {
			t.Fatal("unexpected raster", kind, size, err)
		}
	}
	if checks.Load() != 1 || downloads.Load() != 1 {
		t.Fatal("unexpected download count")
	}
}

func TestTokenPlanImageDownloadPolicy(t *testing.T) {
	for _, tc := range []struct {
		addr    string
		status  int
		mime    string
		size    int64
		blocked bool
	}{
		{addr: "ftp://images.example.org/a"}, {addr: "https://127.0.0.1/a"}, {addr: "https://192.168.1.2/a"}, {addr: "https://[::1]/a"}, {addr: "https://host.local/a"}, {addr: "https://user@images.example.org/a"}, {addr: "https://images.example.org:8443/a"},
		{blocked: true}, {status: 403}, {status: 302}, {status: 200, mime: "text/html"}, {status: 200, mime: "image/jpeg"}, {status: 200, mime: "image/png", size: media.MaxGeneratedImageBytes + 1}, {status: 200, mime: "image/png"},
	} {
		address := tc.addr
		if address == "" {
			address = "https://images.example.org/render?secret=opaque"
		}
		hits := 0
		c := NewImages(ImageConfig{ScreenPublic: func(context.Context, string, map[string]string) error {
			if tc.addr != "" {
				t.Error("invalid URL reached screening")
			}
			if tc.blocked {
				return errors.New("opaque")
			}
			return nil
		}, PublicTransport: resultTransport(func(r *http.Request) (*http.Response, error) {
			hits++
			if tc.addr != "" || tc.blocked || hits > 1 {
				t.Error("forbidden request")
			}
			return &http.Response{StatusCode: tc.status, Header: http.Header{"Content-Type": {tc.mime}, "Location": {"https://127.0.0.1/"}}, ContentLength: tc.size, Body: io.NopCloser(strings.NewReader("not a raster"))}, nil
		})})
		var output tokenPlanOutput
		if err := json.Unmarshal([]byte(fmt.Sprintf(`{"choices":[{"message":{"content":[{"image":%q}]}}]}`, address)), &output); err != nil {
			t.Fatal(err)
		}
		if _, err := c.tokenPlanResult(t.Context(), output, "png"); !errors.Is(err, media.ErrImageFailed) {
			t.Fatalf("expected sanitized download error, got %v", err)
		}
		if tc.status != 0 && hits != 1 {
			t.Fatal("download omitted")
		}
	}
}

// Signed links may use plain HTTP and object stores may omit the image type.
func TestTokenPlanImageUpgradesLinkAndDetectsType(t *testing.T) {
	var raster bytes.Buffer
	if err := png.Encode(&raster, image.NewNRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	c := NewImages(ImageConfig{ScreenPublic: func(context.Context, string, map[string]string) error { return nil },
		PublicTransport: resultTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != "https://images.example.org/a?sig=1" {
				t.Error("link was not upgraded")
			}
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/octet-stream"}}, Body: io.NopCloser(&raster)}, nil
		})})
	body, typ, err := c.downloadResult(t.Context(), "http://images.example.org/a?sig=1")
	if err != nil || typ != "image/png" {
		t.Fatal(typ, err)
	}
	if _, err := convertGenerated(body, typ, "png"); err != nil {
		t.Fatal(err)
	}
}

func TestTokenPlanImageSanitizedErrors(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
		want   error
	}{
		{401, "InvalidApiKey", media.ErrImageUnavailable}, {429, "", media.ErrImageLimited}, {400, "Throttling.AllocationQuota", media.ErrImageQuota}, {403, "Arrearage", media.ErrImageQuota},
		{400, "DataInspectionFailed", media.ErrImageRejected}, {200, "OutputImageSensitiveContentDetected", media.ErrImageRejected}, {400, "InappropriateContent", media.ErrImageRejected},
		{504, "", media.ErrImageTimeout}, {400, "RequestTimeout", media.ErrImageTimeout}, {500, "", media.ErrImageFailed}, {200, "", media.ErrImageFailed},
	} {
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			fmt.Fprintf(w, `{"code":%q,"message":"sensitive upstream response https://private.example/a"}`, tc.code)
		}))
		c := NewImages(ImageConfig{Protocol: tokenPlanImage, Endpoint: up.URL, APIKey: "fixture", Model: "wan2.7-image"})
		_, err := c.GenerateImage(t.Context(), media.ImageRequest{Prompt: "test", Format: "png"})
		up.Close()
		if !errors.Is(err, tc.want) {
			t.Errorf("status %d %s: %v", tc.status, tc.code, err)
		}
	}
	for _, tc := range []struct {
		protocol string
		want     error
	}{{tokenPlanImage, media.ErrImageUnavailable}, {"image_generation", media.ErrImageReferences}} {
		c := NewImages(ImageConfig{Protocol: tc.protocol, Endpoint: "https://invalid.example.org", Model: "test"})
		if _, err := c.GenerateImage(t.Context(), media.ImageRequest{References: []media.ImageReference{{}}}); err != tc.want {
			t.Fatal(err)
		}
	}
}

func TestTokenPlanImageWanParameters(t *testing.T) {
	for _, name := range []string{"wan2.7-image", "wan2.7-image-pro"} {
		var req struct{ Parameters map[string]any }
		if err := json.Unmarshal(tokenPlanBody(name, media.ImageRequest{Prompt: "头像"}), &req); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(req.Parameters, map[string]any{"size": "1024*1024", "n": float64(1), "watermark": false}) {
			t.Fatal("unsupported Wan parameters", req.Parameters)
		}
	}
}

func TestGeneratedRasterUsesDecodedType(t *testing.T) {
	const webp = "UklGRhwAAABXRUJQVlA4TA8AAAAvA0AAAAcQ/Y/+ByKi/wEA"
	for _, typ := range []string{"image/webp", "image/jpeg", "image/x-png; charset=binary", "application/octet-stream"} {
		var output tokenPlanOutput
		raw := fmt.Sprintf(`{"choices":[{"message":{"content":[{"image":"data:%s;base64,%s"}]}}]}`, typ, webp)
		if err := json.Unmarshal([]byte(raw), &output); err != nil {
			t.Fatal(err)
		}
		body, err := new(ImageClient).tokenPlanResult(t.Context(), output, "png")
		if err != nil {
			t.Fatal(typ, err)
		}
		if _, err = png.Decode(bytes.NewReader(body)); err != nil {
			t.Fatal(typ, err)
		}
	}
}

func TestImageFailureCategories(t *testing.T) {
	check := func(err error, kind string, status int, retry bool) {
		t.Helper()
		var f *media.ImageFailure
		if !errors.As(err, &f) || f.Kind != kind || f.Status != status || media.RetryImage(err) != retry || strings.Contains(err.Error(), "private") {
			t.Fatalf("want %s %d retry=%v, got %#v", kind, status, retry, err)
		}
	}
	c := NewImages(ImageConfig{Protocol: tokenPlanImage, Endpoint: "https://private.example", APIKey: "fixture", Model: "test",
		ScreenPublic: func(context.Context, string, map[string]string) error { return errors.New("private") },
	})
	_, err := c.tokenPlanResult(t.Context(), tokenPlanOutput{}, "png")
	check(err, "no_image", 0, true)
	c.config.PublicTransport = resultTransport(func(*http.Request) (*http.Response, error) { return nil, errors.New("private") })
	const address = "https://images.example.org/x?private=1"
	_, _, err = c.downloadResult(t.Context(), address)
	check(err, "egress_denied", 0, false)
	c.config.ScreenPublic = func(context.Context, string, map[string]string) error { return nil }
	_, _, err = c.downloadResult(t.Context(), address)
	check(err, "download", 0, true)
	for _, status := range []int{403, 404, 429, 502} {
		c.config.PublicTransport = resultTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("private"))}, nil
		})
		_, _, err = c.downloadResult(t.Context(), address)
		check(err, "download_http", status, status != 429)
	}
	_, err = convertGenerated([]byte("private"), "image/png", "png")
	check(err, "decode", 0, true)
	_, err = convertGenerated([]byte("private"), "text/html", "png")
	check(err, "unsupported_format", 0, false)
	var oversized bytes.Buffer
	if err := png.Encode(&oversized, image.NewGray(image.Rect(0, 0, 4097, 1))); err != nil {
		t.Fatal(err)
	}
	_, err = convertGenerated(oversized.Bytes(), "image/png", "png")
	check(err, "size_limit", 0, false)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503); io.WriteString(w, "private") }))
	c.config.Endpoint = up.URL
	_, err = c.GenerateImage(t.Context(), media.ImageRequest{})
	up.Close()
	check(err, "submit_http", 503, true)
	_, err = c.GenerateImage(t.Context(), media.ImageRequest{})
	check(err, "submit", 0, true)
	for _, code := range []string{"DataInspectionFailed", "QuotaExceeded", "Throttling", "InvalidApiKey"} {
		check(imageHTTPError("submit_http", 500, code), "submit_http", 500, code == "QuotaExceeded")
	}
}
