package speech

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/shared/media"
)

func TestSpeechArtifactEncoding(t *testing.T) {
	frame := "\xff\xfb\x90\x00" + strings.Repeat("\x00", 413)
	mp3 := frame + frame
	pcm := strings.Repeat("\x00", 4800)
	for _, tc := range []struct {
		name, voice, wantVoice, body, mime, want string
		rejectMP3                                bool
	}{
		{"encoded", "", "default", mp3, "audio/mpeg", "audio/mpeg", false},
		{"pcm response", "chosen", "chosen", pcm, "audio/pcm", "audio/wav", false},
		{"pcm only", "", "default", pcm, "application/octet-stream", "audio/wav", true},
		{"invalid", "", "default", "html", "text/html", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, err := NewSynthesis("https://speech.example.org/tts", "test", "synthesis", "default")
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			client.http.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				status, body, mime := 200, tc.body, tc.mime
				if req.Method == http.MethodPost {
					calls++
					var in struct {
						Input struct{ Voice, Format, Text string }
					}
					wantFormat := "mp3"
					if calls == 2 {
						wantFormat = "pcm"
					}
					if err := json.NewDecoder(req.Body).Decode(&in); err != nil || in.Input.Text != "早安" || in.Input.Voice != tc.wantVoice || in.Input.Format != wantFormat {
						t.Fatal(in, err)
					}
					body, mime = `{"output":{"audio":{"url":"https://mock.aliyuncs.com/result"}}}`, "application/json"
					if tc.rejectMP3 && calls == 1 {
						status, body = 400, "unsupported format"
					}
				} else if req.Header.Get("Authorization") != "" || req.URL.Host != "mock.aliyuncs.com" {
					t.Fatal("unexpected download")
				}
				return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {mime}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			out, err := client.GenerateSpeech(context.Background(), "早安", tc.voice)
			kind, ms := media.InspectAudio(out)
			if (err != nil) != (tc.want == "") || kind != tc.want || (calls == 2) != tc.rejectMP3 || kind == "audio/mpeg" && !bytes.Equal(out, []byte(mp3)) || kind == "audio/wav" && (ms != 100 || string(out[44:]) != pcm) {
				t.Fatal(kind, ms, err, calls)
			}
		})
	}
}
