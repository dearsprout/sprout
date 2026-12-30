package speech

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
)

// Invoked by the executable in the test archive. Fail closed if arguments,
// authentication or the restricted environment differ from the real client.
func TestFakeLocalServer(t *testing.T) {
	if !slices.Contains(os.Args, "--") {
		return
	}
	key := os.Getenv("LLAMA_API_KEY")
	if key == "" || strings.Contains(strings.Join(os.Args, " "), key) || os.Getenv("SPROUT_TEST_SECRET") != "" {
		os.Exit(1)
	}
	arg := func(flag string) string { return os.Args[slices.Index(os.Args, flag)+1] }
	if arg("--host") != "127.0.0.1" || arg("-np") != "1" || !slices.Contains(os.Args, "--no-webui") {
		os.Exit(1)
	}
	var active atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"status":"ok"}`) })
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		if active.Add(1) != 1 || r.Header.Get("Authorization") != "Bearer "+key {
			w.WriteHeader(401)
			return
		}
		var body struct {
			Messages []struct{ Content json.RawMessage }
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Messages) != 2 {
			w.WriteHeader(400)
			return
		}
		var vocab string
		var audio []struct {
			Input struct{ Data, Format string } `json:"input_audio"`
		}
		if json.Unmarshal(body.Messages[0].Content, &vocab) != nil || json.Unmarshal(body.Messages[1].Content, &audio) != nil || len(audio) != 1 || audio[0].Input.Format != "wav" {
			w.WriteHeader(400)
			return
		}
		wave, err := base64.StdEncoding.DecodeString(audio[0].Input.Data)
		if err != nil || len(wave) < 3244 || string(wave[:4]) != "RIFF" {
			w.WriteHeader(400)
			return
		}
		if wave[44] == 1 {
			_ = os.WriteFile("started", []byte("1"), 0600)
			// A canceled client may send its next request before this handler notices.
			active.Add(-1)
			<-r.Context().Done()
			return
		}
		time.Sleep(20 * time.Millisecond)
		// The client may send its next request before this handler returns.
		active.Add(-1)
		fmt.Fprintf(w, `{"choices":[{"message":{"content":"language Chinese<asr_text>%s<|im_end|>"}}]}`, vocab)
	})
	if err := http.ListenAndServe("127.0.0.1:"+arg("--port"), mux); err != nil {
		os.Exit(2)
	}
}

func newFakeLocal(t *testing.T) *Local {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	archive := makeArchive(t, entry{name: "llama-server", body: fmt.Sprintf("#!/bin/sh\nexec %q -test.run=^TestFakeLocalServer$ -- \"$@\"\n", exe)}, entry{name: "lib.1", body: "file"}, entry{name: "lib", link: "lib.1"})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(archive) }))
	t.Cleanup(srv.Close)
	l := NewLocal(t.TempDir(), nil)
	t.Cleanup(l.Close)
	l.status.Supported = true
	l.status.State = data.NotDownloaded
	l.status.Reason = ""
	l.status.TotalBytes = int64(len(archive))
	l.files = []asset{fixtureFile("server.tar.gz", archive, srv.URL)}
	l.client = srv.Client()
	return l
}

func TestLocalLifecycle(t *testing.T) {
	t.Setenv("SPROUT_TEST_SECRET", "must not be inherited")
	l := newFakeLocal(t)
	l.idle = 400 * time.Millisecond
	l.Select(true)
	<-l.done
	if status, previous := l.Availability(); status.State != data.Ready || previous {
		t.Fatalf("not active: %+v", l.Status())
	}
	if !errors.Is(l.Remove(), data.ErrLocalInUse) {
		t.Fatal("deleted selected model")
	}
	a := LocalASR{Local: l, Name: func() string { return "陈\x00思远" }, Words: []string{"sprout", "GitHub", "github", "陈思远"}}
	if a.Streaming() || a.Model() != data.LocalModel {
		t.Fatal("invalid capabilities")
	}
	for _, n := range []int{3198, 3201, 960002} {
		if _, err := a.Transcribe(t.Context(), make([]byte, n)); err == nil {
			t.Fatal("accepted invalid PCM")
		}
	}
	call := func() {
		text, err := a.Transcribe(t.Context(), make([]byte, 3200))
		if err != nil || text != "Sprout 陈思远 GitHub" {
			t.Errorf("transcription: %q, %v", text, err)
		}
	}
	l.slot <- struct{}{}
	first := l.server
	<-l.slot
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(call)
	}
	wg.Wait()
	select {
	case <-first.done:
	case <-time.After(4 * time.Second):
		t.Fatal("idle server remains")
	}
	call()
	l.slot <- struct{}{}
	second := l.server
	<-l.slot
	if second == nil || second.key == first.key {
		t.Fatal("did not rotate key")
	}
	second.kill()
	<-second.done
	call()
	held := make([]byte, 3200)
	held[0] = 1
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := a.Transcribe(ctx, held); result <- err }()
	until := time.Now().Add(3 * time.Second)
	for regularSize(filepath.Join(l.dir, "started")) == 0 {
		if time.Now().After(until) {
			t.Fatal("did not start")
		}
		time.Sleep(time.Millisecond)
	}
	timeout, stop := context.WithTimeout(t.Context(), 40*time.Millisecond)
	defer stop()
	if _, err := a.Transcribe(timeout, held); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("queue did not honor timeout: %v", err)
	}
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Errorf("inflight cancel: %v", err)
	}
	release := l.HoldCall()
	l.Select(false)
	if !errors.Is(l.Remove(), data.ErrLocalInUse) {
		t.Fatal("removed a live call's transcriber")
	}
	call()
	release()
	l.Close()
	restored := NewLocal(filepath.Dir(filepath.Dir(l.dir)), nil)
	defer restored.Close()
	if LocalSupported {
		if _, previous := restored.Availability(); previous {
			t.Fatal("re-enabled prior service on restart")
		}
	}
	l.Select(false)
}

func TestLocalFailureNoRestartLoop(t *testing.T) {
	t.Parallel()
	l := newFakeLocal(t)
	l.Select(true)
	<-l.done
	if l.Status().State != data.Ready {
		t.Fatalf("setup: %+v", l.Status())
	}
	l.stopIdle()
	if err := os.Remove(filepath.Join(l.dir, llamaVersion, "llama-server")); err != nil {
		t.Fatal(err)
	}
	a := LocalASR{Local: l}
	if _, err := a.Transcribe(t.Context(), make([]byte, 3200)); !errors.Is(err, errStart) {
		t.Fatalf("startup: %v", err)
	}
	if s := l.Status(); s.State != data.Failed || s.Reason == "" {
		t.Fatalf("missing failure: %+v", s)
	}
	if _, err := a.Transcribe(t.Context(), make([]byte, 3200)); !errors.Is(err, errASR) {
		t.Fatal("retried automatically")
	}
	if err := l.Retry(); err != nil {
		t.Fatal(err)
	}
	<-l.done
	if l.Status().State != data.Ready {
		t.Fatal("manual repair failed")
	}
	l.Select(false)
	if err := l.Remove(); err != nil {
		t.Fatal(err)
	}
}

func TestLocalVocabularyAndTranscript(t *testing.T) {
	got := data.Vocabulary([]string{" A \t B ", "a b", "\u200b C", "", strings.Repeat("中", 35), "D"}, 3)
	if !slices.Equal(got, []string{"A B", "C", strings.Repeat("中", 32)}) {
		t.Fatalf("unexpected words: %q", got)
	}
	for in, want := range map[string]string{"language None<asr_text>": "", "language Chinese<asr_text>测试<|im_end|>": "测试", "<|zh|>Test": "Test", "language English is fun": "language English is fun"} {
		if transcript(in) != want {
			t.Errorf("%q: %q", in, transcript(in))
		}
	}
}
