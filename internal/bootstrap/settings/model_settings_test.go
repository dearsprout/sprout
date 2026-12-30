package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/speech"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/modelsettings"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func testModelSettings(t *testing.T, raw string, setup ...func(string, map[string]string)) (LiveModels, *modelsettings.Service, string) {
	t.Helper()
	home := t.TempDir()
	for _, d := range []string{"workspace"} {
		sqltest.Require(t, os.MkdirAll(filepath.Join(home, d), 0700))
	}
	path := filepath.Join(home, "config.yaml")
	sqltest.Require(t, os.WriteFile(path, []byte(raw), 0600))
	overrides := map[string]string{"SPROUT_WORKSPACE_DIR": filepath.Join(home, "workspace"), "SPROUT_CACHE_DIR": filepath.Join(home, "cache"), "SPROUT_ROLES": "", "SPROUT_MODEL_PROVIDERS": ""}
	for _, prepare := range setup {
		prepare(home, overrides)
	}
	cfg, err := Load(home, path, overrides)
	sqltest.Require(t, err)
	sqltest.Require(t, cfg.InitializeInstance())
	prompts, err := prompt.Open(filepath.Join(home, "overrides", "prompts"))
	sqltest.Require(t, err)
	routes, err := BuildModelRoutes(cfg)
	sqltest.Require(t, err)
	routes.Local = speech.NewLocal(home, nil)
	t.Cleanup(routes.Local.Close)
	routes.SelectLocal()
	live, stop, err := LoadExtensions(t.Context(), routes, prompts, nil, slog.Default(), SearchDeps{})
	sqltest.Require(t, err)
	t.Cleanup(stop)
	client, err := llm.NewClient(inference.Registrations(cfg.TextProviders))
	sqltest.Require(t, err)
	source := LiveModels{Catalogs: live, Client: client}
	return source, source.ModelService(nil), path
}

func TestModelDirectoryUsesConfiguredProxy(t *testing.T) {
	const target = "127.0.0.1:1"
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != target || r.Header.Get("Authorization") != "" {
			t.Error("invalid proxy tunnel")
			return
		}
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		fmt.Fprint(rw, "HTTP/1.1 200 Connection Established\r\n\r\n")
		rw.Flush()
		req, err := http.ReadRequest(rw.Reader)
		if err != nil || req.Method != http.MethodGet || req.Host != target || req.URL.Path != "/v1/models" || req.Header.Get("Authorization") != "Bearer file-key" {
			t.Error("invalid tunneled directory request")
			return
		}
		const body = `{"data":[{"id":"org/proxied"}]}`
		fmt.Fprintf(rw, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(body), body)
		rw.Flush()
	}))
	defer proxy.Close()
	raw := strings.Replace(providersFixture, "https://example.org", "http://"+target, 1)
	raw += fmt.Sprintf("settings: {network_mode: proxy, network_proxy: %q}\n", proxy.URL)
	_, service, _ := testModelSettings(t, raw)
	snap, err := service.Snapshot(t.Context(), false)
	sqltest.Require(t, err)
	if !slices.Contains(snap.Providers[0].Models, modelsettings.Candidate{ID: "org/proxied"}) {
		t.Fatal("directory bypassed configured proxy", snap.Providers[0].Error)
	}
}

func TestModelSettingsHTTPAndAdmission(t *testing.T) {
	var listed atomic.Int32
	const secret = "sk-fixture-secret"
	// All traffic including the two completion probes stays on loopback.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			t.Error("wrong credential")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/chat/models":
			w.WriteHeader(405)
			fmt.Fprint(w, secret)
		case "/open/models":
			if r.Method != "GET" {
				t.Error("unexpected request")
			}
			listed.Add(1)
			fmt.Fprint(w, `{"data":[{"id":"next"},{"id":"other"},{"id":"embedding-1"}]}`)
		case "/open/responses", "/chat/chat/completions":
			var req struct{ Model string }
			if json.NewDecoder(r.Body).Decode(&req) != nil {
				t.Error("bad model request")
			}
			if r.URL.Path == "/open/responses" {
				if req.Model != "next" {
					t.Error("new request used wrong model", req.Model)
				}
				fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"new"}]}]}`)
			} else {
				if req.Model != "orig" {
					t.Error("old work changed model", req.Model)
				}
				fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"old"}}]}`)
			}
		default:
			t.Error("unexpected endpoint", r.URL.Path)
		}
	}))
	defer upstream.Close()
	const before = "main: {provider: chat, model: 'orig', thinking: disabled, timeout: 97s}"
	const after = "main: {provider: open, model: 'next', timeout: 97s}"
	raw := fmt.Sprintf(`version: 1
# test
secrets: {tavily: opaque-private-string}
model_providers:
  chat: {protocol: chat_completions, base_url: "%[1]s/chat", api_key: %[2]s}
  open: {protocol: responses, base_url: "%[1]s/open", api_key: %[2]s}
  call: {protocol: dashscope-omni, base_url: wss://example.org/ws, api_key: %[2]s, models: [one,two]}
  dictation: {protocol: dashscope-asr, base_url: wss://example.org/asr, api_key: %[2]s, models: [asr,asr2]}
  tts: {protocol: bailian-token-plan-tts, base_url: "%[1]s/tts", api_key: %[2]s, voice: calm, models: [read,read2]}
roles:
  %[3]s  # 备注
  summary: {provider: chat, model: mini, timeout: 30s}
  background: {provider: chat, model: task}
  call: {provider: call, model: one}
  speech: {provider: dictation, model: asr}
  synthesis: {provider: tts, model: read}
security:
  content_safety: {enabled: false, provider: chat, model: review}
`, upstream.URL, secret, before)
	source, service, path := testModelSettings(t, raw)
	db, ctx := sqltest.Database(t)
	db.SetAdmissionSnapshot(func() json.RawMessage { return source.Catalogs.Load().Payload })
	handler := server.New(db, server.Config{ModelSettings: service, Speech: source})
	request := func(method, path, body string, status int) string {
		t.Helper()
		b := sqltest.SettingsRequest(t, handler, method, path, body, status)
		if strings.Contains(b, secret) || strings.Contains(b, "opaque-private-string") || strings.Contains(b, upstream.URL) {
			t.Fatal("leaked private configuration")
		}
		return b
	}
	const base = "/api/v1/models"
	for method, suffix := range map[string]string{"GET": "/settings", "POST": "/refresh", "PATCH": "/roles/main"} {
		req := httptest.NewRequest(method, "http://localhost"+base+suffix, nil)
		req.Header.Set("Origin", "https://other.invalid")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != http.StatusForbidden || listed.Load() != 0 {
			t.Fatal("cross-origin model settings request", method, response.Code)
		}
	}
	var snap modelsettings.Snapshot
	get := func(method, suffix, body string) {
		t.Helper()
		snap = modelsettings.Snapshot{}
		sqltest.Require(t, json.Unmarshal([]byte(request(method, base+suffix, body, 200)), &snap))
	}
	get("GET", "/settings", "")
	if snap.Revision == 0 || snap.Status != "applied" || len(snap.Roles) != 9 || len(snap.Providers) != 6 {
		t.Fatal(snap)
	}
	if !slices.ContainsFunc(snap.Providers, func(p modelsettings.Provider) bool {
		return p.ID == "chat" && p.Error == "该提供商不支持列出模型" && len(p.Models) == 3
	}) {
		t.Fatal(snap.Providers)
	}
	rev := snap.Revision
	get("GET", "/settings", "")
	if listed.Load() != 1 {
		t.Fatal("cache missed")
	}
	get("POST", "/refresh", "")
	if listed.Load() != 2 || snap.Revision != rev {
		t.Fatal("manual refresh failed")
	}
	room, err := db.CreateSession(ctx, chatdata.SessionInput{Title: "models"})
	sqltest.Require(t, err)
	submit := func() workdata.Work {
		t.Helper()
		var accepted workdata.Work
		sqltest.Require(t, json.Unmarshal([]byte(request("POST", "/api/v1/sessions/"+room.ID+"/messages", fmt.Sprintf(`{"id":%q,"text":"test"}`, recorderr.NewID()), 202)), &accepted))
		return accepted
	}
	original := submit()
	body := func(rev int64, p, m string) string {
		return fmt.Sprintf(`{"revision":%d,"providerId":%q,"modelId":%q}`, rev, p, m)
	}
	request("PATCH", base+"/roles/main", body(rev, "open", "unlisted"), 400)
	request("PATCH", base+"/roles/main", body(rev, "call", "one"), 400)
	request("PATCH", base+"/roles/main", `{"revision":1,"modelId":null}`, 400)
	request("PATCH", base+"/roles/missing", body(rev, "open", "next"), 404)
	get("PATCH", "/roles/main", body(rev, "open", "next"))
	if snap.Revision == rev || snap.Roles[0].ProviderID != "open" || snap.Roles[0].ModelID != "next" {
		t.Fatal(snap)
	}
	request("PATCH", base+"/roles/summary", body(rev, "open", "other"), 409)
	b, err := os.ReadFile(path)
	sqltest.Require(t, err)
	info, err := os.Stat(path)
	sqltest.Require(t, err)
	if string(b) != strings.Replace(raw, before, after, 1) || info.Mode().Perm() != 0600 {
		t.Fatal("save modified unrelated bytes or permissions")
	}
	if got := request("GET", "/api/v1/models", "", 200); !strings.HasPrefix(got, `["next",`) {
		t.Fatal(got)
	}
	current := submit()
	if original.Model != "orig" || current.Model != "next" {
		t.Fatal("work admission has stale model", original.Model, current.Model)
	}
	for _, v := range []struct {
		w         workdata.Work
		ref, text string
	}{{original, "chat/orig", "old"}, {current, "open/next", "new"}} {
		rawSnapshot, err := db.WorkPrompts(ctx, room.ID, v.w.ID)
		sqltest.Require(t, err)
		saved, err := prompt.Decode(rawSnapshot)
		sqltest.Require(t, err)
		agents, err := restoreAgents(source.Catalogs.Load().Routes.Config.Config, nil)(saved)
		sqltest.Require(t, err)
		selected := agents["chat"].Agent.Model
		if selected.Ref != v.ref || selected.Timeout != 97*time.Second {
			t.Fatal(selected)
		}
		response, err := source.Client.Complete(ctx, llm.Request{Model: selected.Ref, Thinking: selected.Thinking, Messages: agent.Messages([]agent.Item{agent.Text("user", "local test")})}, nil)
		sqltest.Require(t, err)
		if response.Message.Text() != v.text {
			t.Fatal("wrong response")
		}
	}
	get("PATCH", "/roles/summary", body(snap.Revision, "open", "other"))
	if a := source.Catalogs.Load().Agents["activity"].Agent.Model; a.Ref != "open/other" || a.Timeout != 30*time.Second {
		t.Fatal(a)
	}
	get("PATCH", "/roles/browser", body(snap.Revision, "open", "next"))
	if source.Catalogs.Load().Agents["browser"].Agent.Model.Ref != "open/next" {
		t.Fatal("browser not updated")
	}
	old := source.Catalogs.Load().Routes
	get("PATCH", "/roles/call", body(snap.Revision, "call", "two"))
	get("PATCH", "/roles/speech", body(snap.Revision, "dictation", "asr2"))
	get("PATCH", "/roles/synthesis", body(snap.Revision, "tts", "read2"))
	updated := source.Catalogs.Load().Routes
	if old.ASR.Model() != "asr" || updated.ASR.Model() != "asr2" || updated.Config.Models.Call.Model != "two" || old.Config.Models.Call.Model != "one" || updated.Config.Models.Synthesis.Model != "read2" || old.Config.Synthesis == updated.Config.Synthesis {
		t.Fatal("media routes not pinned")
	}
	cfg, err := Load(updated.Config.Home, path, updated.Config.Overrides)
	sqltest.Require(t, err)
	if cfg.Models != updated.Config.Models || cfg.ConfigRevision != snap.Revision {
		t.Fatal("restart differs from live route")
	}
}

func TestModelMediaSnapshots(t *testing.T) {
	raw := strings.Replace(providersFixture, "\nroles:\n", `
  pictures: {protocol: image_generation, base_url: "https://example.org/images", api_key: dummy, models: [still, photo]}
  clips: {protocol: video_generation, base_url: "https://example.org/videos", api_key: dummy, models: [movie, short]}
roles:
  image: {provider: pictures, model: still}
  video: {provider: clips, model: movie}
`, 1)
	source, _, _ := testModelSettings(t, raw)
	old := source.Catalogs.Load().Snapshot
	snap, err := source.Save(t.Context(), data.Image, "pictures", "photo", source.Current().Revision)
	sqltest.Require(t, err)
	_, err = source.Save(t.Context(), data.Video, "clips", "short", snap.Revision)
	sqltest.Require(t, err)
	restore := restoreAgents(source.Catalogs.Load().Routes.Config.Config, nil)
	before, err := restore(old)
	sqltest.Require(t, err)
	after, err := restore(source.Catalogs.Load().Snapshot)
	sqltest.Require(t, err)
	if before["chat"].ImageModel.Ref != "pictures/still" || before["chat"].VideoModel != "clips/movie" ||
		after["chat"].ImageModel.Ref != "pictures/photo" || after["chat"].VideoModel != "clips/short" {
		t.Fatal("media selection did not follow admission snapshot")
	}
}

func TestModelSaveConflictAndValidation(t *testing.T) {
	raw := strings.Replace(providersFixture, "api_key: file-key", "api_key: file-key, models: [{name: flash, thinking: [disabled]}, {name: auto, thinking: [enabled]}, {name: alt, thinking: [disabled]}]", 1)
	source, _, path := testModelSettings(t, raw)
	rev := source.Current().Revision
	verify := func(want string) {
		t.Helper()
		b, err := os.ReadFile(path)
		sqltest.Require(t, err)
		if string(b) != want {
			t.Fatal("unexpected file modification")
		}
	}
	_, err := source.Save(t.Context(), data.Main, "text", "auto", rev)
	if !errors.Is(err, recorderr.ErrInvalid) || !strings.Contains(err.Error(), "thinking") {
		t.Fatal(err)
	}
	verify(raw)
	if source.Current().Revision != rev {
		t.Fatal("invalid role published")
	}
	result := make(chan error, 2)
	for _, role := range []data.Role{data.Main, data.Summary} {
		go func() { _, err := source.Save(context.Background(), role, "text", "alt", rev); result <- err }()
	}
	a, b := <-result, <-result
	if a != nil {
		a, b = b, a
	}
	if a != nil || !errors.Is(b, recorderr.ErrConflict) {
		t.Fatal("racing writes", a, b)
	}
	rev = source.Current().Revision
	external := raw + "# external\n"
	sqltest.Require(t, os.WriteFile(path, []byte(external), 0600))
	if _, err := source.Save(t.Context(), data.Main, "text", "flash", rev); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatal(err)
	}
	verify(external)
	temps, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".model-*.yaml"))
	if err != nil || len(temps) > 0 {
		t.Fatal("temporary files left behind")
	}
}

func TestSaveBuiltinKeepsInheritedRuntime(t *testing.T) {
	raw, _, _ := strings.Cut(mixedFixture, "  background:")
	source, _, _ := testModelSettings(t, raw)
	_, err := source.Save(t.Context(), data.Background, "text", "auto", source.Current().Revision)
	sqltest.Require(t, err)
	cfg := source.Catalogs.Load().Routes.Config
	if cfg.ResolveRole("background") != cfg.ResolveRole("main") || cfg.BuiltinRole("background").Model != "auto" || cfg.BuiltinPath("background") != "roles.background.builtin" {
		t.Fatal("saving a base selection changed the inherited runtime")
	}
}
