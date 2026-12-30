package model

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/shared/media"
)

func TestTokenPlanVideoRequests(t *testing.T) {
	for _, tc := range []struct {
		model string
		n     int
		kinds string
	}{
		{"happywan", 0, ""}, {"happywan", 2, "first_frame,last_frame"}, {"wan3.0-video", 1, "first_frame"},
		{"happyhorse-1.1-t2v", 0, ""}, {"happyhorse-1.1-i2v", 1, "first_frame"}, {"happyhorse-1.1-r2v", 2, "reference_image,reference_image"},
		{"happyhorse-1.1-t2v", 1, "reject"}, {"happyhorse-1.1-i2v", 2, "reject"}, {"happyhorse-1.1-r2v", 0, "reject"},
	} {
		raw, err := videoBody(tc.model, media.VideoRequest{Prompt: "风", References: make([]media.ImageReference, tc.n)})
		if tc.kinds == "reject" {
			if err == nil {
				t.Fatal(tc)
			}
			continue
		}
		var body struct {
			Input      struct{ Media []struct{ Type string } }
			Parameters map[string]any
		}
		if err != nil || json.Unmarshal(raw, &body) != nil || body.Parameters["resolution"] != "720P" || body.Parameters["duration"] != float64(5) || body.Parameters["watermark"] != false {
			t.Fatal(tc, err)
		}
		var kinds []string
		for _, m := range body.Input.Media {
			kinds = append(kinds, m.Type)
		}
		if strings.Join(kinds, ",") != tc.kinds {
			t.Fatal(tc, kinds)
		}
	}
}
func TestTokenPlanVideoResume(t *testing.T) {
	clip, err := os.ReadFile("../../shared/media/testdata/clip.mp4")
	if err != nil {
		t.Fatal(err)
	}
	var posts, polls, checks atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("auth")
		}
		if r.Method == "POST" {
			if r.Header.Get("X-DashScope-Async") != "enable" {
				t.Error("missing async")
			}
			posts.Add(1)
			fmt.Fprint(w, `{"output":{"task_id":"job-1"}}`)
			return
		}
		if r.URL.Path != "/api/v1/tasks/job-1" {
			t.Error("path")
		}
		if polls.Add(1) == 1 {
			fmt.Fprint(w, `{"output":{"task_status":"RUNNING"}}`)
			return
		}
		fmt.Fprint(w, `{"output":{"task_status":"SUCCEEDED","video_url":"http://cdn.example.org/clip?signature=private"}}`)
	}))
	defer server.Close()
	cfg := VideoConfig{Protocol: tokenPlanVideo, Endpoint: server.URL, APIKey: "fixture", Model: "happywan",
		ScreenPublic: func(ctx context.Context, url string, h map[string]string) error {
			checks.Add(1)
			if !strings.HasPrefix(url, "https://") {
				t.Error("upgrade")
			}
			return nil
		},
		PublicTransport: resultTransport(func(r *http.Request) (*http.Response, error) {
			if checks.Load() != 1 || r.Header.Get("Authorization") != "" || r.URL.Scheme != "https" {
				t.Error("unsafe download")
			}
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"video/mp4"}}, Body: io.NopCloser(bytes.NewReader(clip))}, nil
		})}
	var saved string
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err = NewVideos(cfg).GenerateVideo(ctx, media.VideoRequest{Prompt: "风", Submitted: func(_ context.Context, id string) error { saved = id; cancel(); return nil }})
	if !errors.Is(err, context.Canceled) || saved != "job-1" {
		t.Fatal(err, saved)
	}
	c := NewVideos(cfg)
	c.pollInterval = time.Millisecond
	out, err := c.GenerateVideo(t.Context(), media.VideoRequest{TaskID: saved})
	if err != nil || !bytes.Equal(out.Content, clip) || posts.Load() != 1 || polls.Load() != 2 {
		t.Fatal(err, posts.Load(), polls.Load())
	}
	for code, want := range map[string]error{"QuotaExceeded": media.ErrVideoQuota, "Throttling": media.ErrVideoLimited, "DataInspectionFailed": media.ErrVideoRejected, "Timeout": media.ErrVideoTimeout, "InvalidAPIKey": media.ErrVideoUnavailable} {
		if videoError(imageStatus(400, code)) != want {
			t.Fatal(code)
		}
	}
}

func TestAvatarVideoProfileMatchesProtocol(t *testing.T) {
	for _, tc := range []struct{ protocol, model, mode string }{
		{tokenPlanVideo, "happywan", media.VideoEnds}, {tokenPlanVideo, "wan3.0-video", media.VideoEnds},
		{tokenPlanVideo, "happyhorse-1.1-t2v", media.VideoText}, {tokenPlanVideo, "happyhorse-1.1-i2v", media.VideoFirst},
		{tokenPlanVideo, "happyhorse-1.1-r2v", media.VideoReference}, {"video_generation", "happywan", media.VideoText},
		{tokenPlanVideo, "other", ""},
	} {
		p := NewVideos(VideoConfig{Endpoint: "https://example.org", Protocol: tc.protocol, Model: tc.model, APIKey: "fixture"}).VideoProfile(t.Context())
		if p.Mode != tc.mode {
			t.Fatal(tc, p)
		}
	}
	if p := NewVideos(VideoConfig{}).VideoProfile(t.Context()); p.Mode != "" || p.Model != "" {
		t.Fatal(p)
	}
}
