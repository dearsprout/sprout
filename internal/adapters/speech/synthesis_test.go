package speech

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProviderScope(t *testing.T) {
	for _, u := range []string{"http://example.org", "https://user:secret@example.org/tts", "https://example.org/tts?key=secret"} {
		if _, err := NewSynthesis(u, "secret", "tts-test", "voice-test"); err == nil {
			t.Fatal(u)
		}
	}
	c, err := NewSynthesis("https://speech.example.org/tts", "secret", "tts-test", "voice-test")
	if err != nil || !c.Available() {
		t.Fatal(err)
	}
}
func TestTranscriptionWAVAndBounds(t *testing.T) {
	var calls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "Bearer test" {
			t.Error("missing auth")
		}
		var in map[string]any
		json.NewDecoder(r.Body).Decode(&in)
		if in["model"] != "qwen-audio-3.0-asr-flash" {
			t.Error(in)
		}
		msg := in["input"].(map[string]any)["messages"].([]any)[0].(map[string]any)
		data := msg["content"].([]any)[0].(map[string]any)["input_audio"].(map[string]any)["data"].(string)
		raw, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(data, "data:audio/wav;base64,"))
		if string(raw[:4]) != "RIFF" || binary.LittleEndian.Uint32(raw[24:]) != 16000 || len(raw) != 3244 {
			t.Error("invalid WAV")
		}
		w.Write([]byte(`{"output":{"text":"test phrase"}}`))
	}))
	defer upstream.Close()
	c := &providerClient{key: "test", http: upstream.Client()}
	text, e := c.transcribe(context.Background(), upstream.URL, TokenPlanASRModel, make([]byte, 3200))
	if e != nil || text != "test phrase" {
		t.Fatal(text, e)
	}
	if calls != 1 {
		t.Fatal("invalid audio reached provider")
	}
}
func TestProviderRejectsOversizedAndUnsafeDownload(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oversized" {
			w.Write(bytes.Repeat([]byte("x"), 65537))
			return
		}
		w.Write([]byte(`{"output":{"audio":{"url":"http://127.0.0.1/private"}}}`))
	}))
	defer server.Close()
	c := &SynthesisClient{providerClient: providerClient{key: "test", http: server.Client()}, endpoint: server.URL, model: "tts-test", voice: "voice-test"}
	var out any
	if c.postTo(context.Background(), server.URL+"/oversized", nil, &out) == nil {
		t.Fatal("accepted oversized")
	}
	if _, e := c.Synthesize(context.Background(), "test"); e == nil {
		t.Fatal("unsafe URL accepted")
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestKnownAudioBucketIsUpgradedWithoutCredentials(t *testing.T) {
	calls := 0
	c, _ := NewSynthesis("https://speech.example.org/tts", "private-key", "tts-test", "voice-test")
	c.http = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		body := ""
		if calls == 1 {
			var request map[string]any
			json.NewDecoder(r.Body).Decode(&request)
			if r.URL.String() != "https://speech.example.org/tts" || r.Header.Get("Authorization") != "Bearer private-key" || request["model"] != "tts-test" || request["input"].(map[string]any)["voice"] != "voice-test" {
				t.Fatal("wrong synthesis route")
			}
			body = `{"output":{"audio":{"url":"http://dashscope-result-bj.oss-cn-beijing.aliyuncs.com/audio.pcm?signature=private"}}}`
		} else {
			if r.URL.Scheme != "https" || r.Header.Get("Authorization") != "" {
				t.Fatal("insecure media download")
			}
			body = "\x01\x02\x03\x04"
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	pcm, e := c.Synthesize(context.Background(), "test")
	if e != nil || len(pcm) != 4 || calls != 2 {
		t.Fatal(len(pcm), e, calls)
	}
}
