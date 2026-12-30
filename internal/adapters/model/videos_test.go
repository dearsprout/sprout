package model

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	modelcontract "github.com/dearsprout/sprout/internal/shared/media"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestVideoProviderInlineContract(t *testing.T) {
	var redirects atomic.Int64
	original := []byte("MP4 fixture bytes")
	thumbnail := []byte("PNG fixture bytes")
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/never-fetch" {
			redirects.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		var body struct{ Model, Prompt, Format string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.Method != http.MethodPost ||
			body.Model != "fixture" || body.Prompt != "A blue square" || body.Format != "mp4" ||
			r.Header.Get("Idempotency-Key") != "sha-id" || r.Header.Get("Authorization") != "Bearer fixture-only" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/raw":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(original)
		case "/inline":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{
				"b64_json": base64.StdEncoding.EncodeToString(original), "thumbnail_b64_json": base64.StdEncoding.EncodeToString(thumbnail),
			}}})
		case "/url":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"url":"/never-fetch"}]}`))
		case "/redirect":
			http.Redirect(w, r, "/never-fetch", http.StatusTemporaryRedirect)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer provider.Close()

	for _, route := range []string{"/raw", "/inline", "/url", "/redirect"} {
		t.Run(route[1:], func(t *testing.T) {
			client := NewVideos(VideoConfig{Endpoint: provider.URL + route, Model: "fixture", APIKey: "fixture-only"})
			if !client.Available() {
				t.Fatal("fixture provider not available")
			}
			video, err := client.GenerateVideo(t.Context(), modelcontract.VideoRequest{Prompt: "A blue square", Key: "sha-id"})
			switch route {
			case "/raw", "/inline":
				if err != nil || !bytes.Equal(video.Content, original) {
					t.Fatalf("response = %+v, %v", video, err)
				}
				if route == "/inline" && !bytes.Equal(video.Thumbnail, thumbnail) || route == "/raw" && len(video.Thumbnail) != 0 {
					t.Fatalf("thumbnail = %q", video.Thumbnail)
				}
			default:
				if err == nil || len(video.Content) != 0 {
					t.Fatalf("non-inline video accepted = %+v, %v", video, err)
				}
			}
		})
	}
	if redirects.Load() != 0 {
		t.Fatal("provider redirected the video request")
	}
	unavailable := NewVideos(VideoConfig{Endpoint: "http://provider.invalid", Model: "fixture"})
	if unavailable.Available() {
		t.Fatal("non-loopback HTTP provider accepted")
	}
	if _, err := unavailable.GenerateVideo(t.Context(), modelcontract.VideoRequest{}); !errors.Is(err, modelcontract.ErrVideoUnavailable) {
		t.Fatalf("unavailable provider = %v", err)
	}
}
