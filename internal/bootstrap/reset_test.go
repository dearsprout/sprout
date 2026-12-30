package bootstrap

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/bootstrap/service"
	"github.com/dearsprout/sprout/internal/bootstrap/settings"
	"github.com/dearsprout/sprout/internal/config"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	"github.com/dearsprout/sprout/internal/transport/cli/control"
)

func TestGenerationGateJoinsCancelledRequests(t *testing.T) {
	var gate generationGate
	ctx, cancel := context.WithCancel(context.Background())
	entered, finished := make(chan struct{}), make(chan struct{})
	gate.enable(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(entered); <-r.Context().Done(); close(finished) }))
	done := make(chan struct{})
	go func() { gate.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil)); close(done) }()
	<-entered
	drained := gate.disable()
	select {
	case <-drained:
		t.Fatal("joined active handler")
	default:
	}
	blocked := httptest.NewRecorder()
	gate.ServeHTTP(blocked, httptest.NewRequest("POST", "/", nil))
	if blocked.Code != 503 {
		t.Fatal(blocked.Code)
	}
	cancel()
	select {
	case <-drained:
	case <-time.After(time.Second):
		t.Fatal("request not cancelled/joined")
	}
	<-finished
	<-done
	gate.enable(context.Background(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	rr := httptest.NewRecorder()
	gate.ServeHTTP(rr, httptest.NewRequest("GET", "/", nil))
	if rr.Code != 204 {
		t.Fatal(rr.Code)
	}
}

func TestAssistantResetHTTPReopensFreshRuntime(t *testing.T) {
	// Short private paths avoid the platform's Unix-socket path limit. No env
	// inheritance, production paths, model calls or external providers are used.
	root, err := os.MkdirTemp("", "sprout-reset-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	cfg := settings.Options{Config: config.Config{Home: filepath.Join(root, "home"), WorkspaceDir: filepath.Join(root, "workspace"), CacheRoot: filepath.Join(root, "cache"), Listen: "127.0.0.1:0", DatabasePath: filepath.Join(root, "db", "sprout.db")}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil))) }()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(20 * time.Second):
			t.Error("daemon did not stop")
		}
	}()
	var status control.Status
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		status, err = service.Probe(context.Background(), cfg.Home)
		if err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal("start", err)
	}
	cfg.InstanceID, err = cfg.ReadInstanceID()
	if err != nil || cfg.InstanceID == "" {
		t.Fatal("missing ID", err)
	}
	client := &http.Client{Timeout: 15 * time.Second}
	call := func(method, path, body string, want int) map[string]any {
		t.Helper()
		r, _ := http.NewRequest(method, status.URL+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		resp, e := client.Do(r)
		if e != nil {
			t.Fatal(e)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("%s %s = %d %s", method, path, resp.StatusCode, raw)
		}
		out := map[string]any{}
		if e = json.Unmarshal(raw, &out); e != nil {
			t.Fatalf("json %s: %v", raw, e)
		}
		return out
	}
	// No polling after readiness or a reset response: template creation must
	// finish before either boundary, even without a configured model.
	templates := map[string]string{}
	for _, id := range []string{"identity", "soul", "user", "memory", "agents"} {
		templates[id] = promptdata.Block("memory/" + id)
	}
	assertTemplates := func() {
		t.Helper()
		for id, want := range templates {
			doc := call("GET", "/api/v1/assistant/persona/documents/"+id, "", 200)
			if doc["exists"] != true || doc["markdown"] != want {
				t.Fatalf("unexpected %s at readiness: %v", id, doc)
			}
		}
	}
	assertTemplates()
	assertStickers := func() string {
		t.Helper()
		items := call("GET", "/api/v1/stickers", "", 200)["stickers"].([]any)
		if len(items) != 13 {
			t.Fatalf("got %d stickers at readiness", len(items))
		}
		first := items[0].(map[string]any)
		if first["favorite"] != true || first["title"] != "你好" {
			t.Fatalf("unexpected first sticker at readiness: %v", first)
		}
		return first["id"].(string)
	}
	id := assertStickers()
	call("PATCH", "/api/v1/stickers/"+id, `{"favorite":false}`, 200)
	session := call("POST", "/api/v1/sessions", `{"title":"old private chat"}`, 201)
	if session["id"] == nil {
		t.Fatal(session)
	}
	for id := range templates {
		if err := os.WriteFile(filepath.Join(cfg.AssistantHome(), strings.ToUpper(id)+".md"), []byte("old private content"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	override := filepath.Join(cfg.WorkspaceDir, "prompts", "memory", "agents.md")
	if err := os.MkdirAll(filepath.Dir(override), 0700); err != nil {
		t.Fatal(err)
	}
	templates["agents"] = "# 本工作区的约定\n"
	if err := os.WriteFile(override, []byte(templates["agents"]), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.Home, "config.yaml"), []byte("version: 1\nsettings: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// Verify origin policy before the first destructive request.
	bad, _ := http.NewRequest("POST", status.URL+"/api/v1/server/reset", nil)
	bad.Header.Set("Origin", "https://attacker.invalid")
	resp, err := client.Do(bad)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatal(resp.StatusCode)
	}
	call("POST", "/api/v1/server/reset", `{"scope":"all"}`, 400)
	streamCtx, stopStream := context.WithCancel(context.Background())
	defer stopStream()
	req, _ := http.NewRequestWithContext(streamCtx, "GET", status.URL+"/api/v1/server/reset/events?afterSeq=0", nil)
	stream, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	event := make(chan string, 1)
	go func() {
		scan := bufio.NewScanner(stream.Body)
		for scan.Scan() {
			if strings.HasPrefix(scan.Text(), "data: ") {
				event <- scan.Text()
				return
			}
		}
		event <- "EOF"
	}()
	for n := 1; n <= 2; n++ {
		out := call("POST", "/api/v1/server/reset", "{}", 200)
		if id, e := cfg.ReadInstanceID(); e != nil || id != cfg.InstanceID {
			t.Fatal("reset changed instance-id", e)
		}
		if len(out) != 3 || out["ok"] != true || out["resetEpoch"] != float64(n) || out["resetAtMs"].(float64) <= 0 {
			t.Fatal(out)
		}
		assertTemplates()
		assertStickers()
		call("GET", "/healthz", "", 200)
	}
	select {
	case data := <-event:
		if !strings.Contains(data, `"resetEpoch":1`) && !strings.Contains(data, `"resetEpoch":2`) {
			t.Fatal(data)
		}
	case <-time.After(time.Second):
		t.Fatal("missing reset event")
	}
	stopStream()
	if _, err := os.Stat(filepath.Join(cfg.Home, "config.yaml")); err != nil {
		t.Fatal("configuration lost", err)
	}
	old := fmt.Sprint(session["id"])
	resp, err = client.Get(status.URL + "/api/v1/sessions/" + old + "/messages")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != 200 || strings.TrimSpace(string(raw)) != "[]" {
		t.Fatalf("old history: %d %s %v", resp.StatusCode, raw, err)
	}
	fresh := call("POST", "/api/v1/sessions", `{"title":"fresh"}`, 201)
	if fresh["id"] == old {
		t.Fatal("session id reused")
	}
}
