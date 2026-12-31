package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/features/modelsettings"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

const presetFixture = `version: 1
model_providers:
  plan: {protocol: chat_completions, base_url: https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1, api_key: secret-plan}
  mini: {protocol: chat_completions, base_url: https://api.minimaxi.com/v1, api_key: secret-mini}
roles:
  main: {provider: plan, model: qwen3.8-flash, thinking: disabled}
  background: {provider: mini, model: MiniMax-M4}
  summary: {provider: plan, model: qwen3.8-flash, thinking: disabled}
  browser: {provider: plan, model: qwen3.8-flash, timeout: 70s, thinking: disabled, image_input: true}
`

func TestPresetCandidatesAndAssembly(t *testing.T) {
	src, _, path := testModelSettings(t, presetFixture)
	routes := src.Catalogs.Load().Routes
	cfg := routes.Config
	q, ok := src.Client.Model("plan/qwen3.8-flash")
	if !ok || cfg.Models.Main.Thinking != "disabled" || cfg.Models.Summary.Thinking != "disabled" || !slices.Contains(q.Thinking, "disabled") || !cfg.Models.Browser.ImageInput || !cfg.AcceptsModelImages("plan/qwen3.8-flash") || q.ContextWindow != 1000000 || q.MaxOutputTokens != 131072 {
		t.Fatal("main, summary or browser lost catalog capabilities", q)
	}
	checkMini := func(name string, force bool) {
		t.Helper()
		spec, ok := src.Client.Model("mini/" + name)
		active := src.Catalogs.Load()
		if !ok || !slices.Equal(spec.Inputs, []llm.Modality{"text", "image"}) || !slices.Equal(spec.Thinking, []llm.ThinkingMode{"default"}) || spec.ForceTool != force || spec.ContextWindow != 1000000 || !active.Routes.Config.AcceptsModelImages("mini/"+name) || !active.Agents["app_builder"].Agent.Model.ImageInput {
			t.Fatal("MiniMax capabilities", spec)
		}
	}
	checkMini("MiniMax-M4", false)
	var plan, mini atomic.Int32
	var down atomic.Bool
	svc := modelsettings.New(src, func(endpoint, key string) modelsettings.ListModels {
		return func(ctx context.Context) ([]string, error) {
			switch endpoint {
			case "https://api.minimax.cn/v1/models":
				n := mini.Add(1)
				if down.Load() {
					return nil, errors.New("private failure")
				}
				if key == "replacement" {
					return []string{"fresh-id"}, nil
				}
				if key != "secret-mini" {
					t.Error("wrong MiniMax credential")
				}
				ids := []string{"MiniMax-M4", "MiniMax-M3.1-Flash", "other-text", "music-2.6"}
				if n >= 2 {
					ids = append(ids, "just-added")
				}
				return ids, nil
			case "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1/models":
				if key != "secret-plan" {
					t.Error("wrong Token Plan credential")
				}
				plan.Add(1)
				return []string{"qwen3.8-flash", "qwen-audio-3.0-realtime-plus"}, nil
			default:
				t.Error("unexpected endpoint")
				return nil, errors.New("unexpected")
			}
		}
	}, nil, nil)
	db, ctx := sqltest.Database(t)
	handler := server.New(db, server.Config{ModelSettings: svc})
	sqltest.SettingsRequest(t, handler, "GET", "/api/v1/models", "", 200)
	if len(svc.TextModels()) != 2 || plan.Load()+mini.Load() != 0 {
		t.Fatal("non-settings read fetched directory")
	}
	snap, err := svc.Snapshot(ctx, false)
	sqltest.Require(t, err)
	if plan.Load() != 1 || mini.Load() != 1 {
		t.Fatal("expected one query per account")
	}
	patch := func(role data.Role, id string) {
		t.Helper()
		snap, err = svc.Set(ctx, role, "mini", id, snap.Revision)
		sqltest.Require(t, err)
	}
	patch(data.Background, "MiniMax-M3.1-Flash")
	checkMini("MiniMax-M3.1-Flash", true)
	patch(data.Main, "other-text")
	patch(data.Browser, "other-text")
	unknown, ok := src.Client.Model("mini/other-text")
	current := src.Catalogs.Load().Routes.Config.Models
	if !ok || unknown.ForceTool || !slices.Equal(unknown.Inputs, []llm.Modality{"text"}) || current.Main.Thinking != "" || current.Browser.ImageInput || current.Browser.Thinking != "" || current.Browser.Timeout != "70s" || current.Summary.Thinking != "disabled" || mini.Load() != 1 {
		t.Fatal("incompatible role fields or duplicate lookup", unknown)
	}
	patch(data.Main, "just-added")
	if mini.Load() != 2 {
		t.Fatal("PATCH lookup on miss", mini.Load())
	}
	saved, err := svc.ReplaceKey(ctx, snap.Revision, "mini", "replacement")
	sqltest.Require(t, err)
	snap = saved.Settings
	if !saved.Verified || mini.Load() != 3 || plan.Load() != 1 {
		t.Fatal("key verification was not reused")
	}
	for _, p := range snap.Providers {
		if p.ID == "mini" && (!slices.Contains(p.Models, modelsettings.Candidate{ID: "fresh-id"}) || slices.Contains(p.Models, modelsettings.Candidate{ID: "MiniMax-M4"})) {
			t.Fatal("retained previous credential's directory")
		}
	}
	down.Store(true)
	snap, err = svc.Snapshot(ctx, true)
	sqltest.Require(t, err)
	out := sqltest.SettingsRequest(t, handler, "PATCH", "/api/v1/models/roles/main", fmt.Sprintf(`{"revision":%d,"providerId":"mini","modelId":"fresh-id"}`, snap.Revision), 400)
	if !strings.Contains(out, "模型目录查询失败") || strings.Contains(out, "private failure") {
		t.Fatal("unsafe or missing lookup diagnostic")
	}
	patch(data.Main, "MiniMax-M4")
	patch(data.Summary, "other-text")
	if mini.Load() != 4 {
		t.Fatal("retried a recent failure")
	}
	raw, err := os.ReadFile(path)
	sqltest.Require(t, err)
	if strings.Contains(string(raw), "models:") {
		t.Fatal("unexpected directory in YAML")
	}
}

func TestPresetDeclarationsRejected(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	for _, endpoint := range []string{"https://API.MINIMAX.CN:443/v1", "https://api.minimaxi.com/v1", "wss://api.openai.com/v1/realtime", "https://dashscope.aliyuncs.com", "https://token-plan.cn-beijing.maas.aliyuncs.com"} {
		for _, value := range []string{"[sensitive-id]", "[]", "null", "[{name: sensitive-id}]", "bad-type"} {
			entry := fmt.Sprintf("p: {protocol: chat_completions, base_url: %s, api_key: sensitive-key, models: %s}", endpoint, value)
			for _, env := range []bool{false, true} {
				raw := "version: 1\nmodel_providers:\n  " + entry + "\n"
				overrides := map[string]string{"SPROUT_MODEL_PROVIDERS": ""}
				if env {
					raw = "version: 1\n"
					overrides["SPROUT_MODEL_PROVIDERS"] = entry
				}
				sqltest.Require(t, os.WriteFile(path, []byte(raw), 0600))
				_, err := Load(home, path, overrides)
				if err == nil || !strings.Contains(err.Error(), "model_providers.p.models") || !strings.Contains(err.Error(), "删除") || strings.Contains(err.Error(), "sensitive") {
					t.Fatal("unsafe or missing configuration diagnostic")
				}
			}
		}
	}
	src, _, _ := testModelSettings(t, providersFixture)
	db, _ := sqltest.Database(t)
	svc := modelsettings.New(src, func(endpoint, key string) modelsettings.ListModels {
		t.Fatal("invalid request triggered lookup")
		return nil
	}, nil, nil)
	handler := server.New(db, server.Config{ModelSettings: svc})
	for _, models := range []string{"[]", `["example"]`, "null"} {
		payload := fmt.Sprintf(`{"revision":%d,"vendorId":"openai","apiKey":"private-test","models":%s}`, src.Current().Revision, models)
		sqltest.SettingsRequest(t, handler, "POST", "/api/v1/models/accounts", payload, 400)
	}
}

func TestModelDiscoveryOnlyForSettings(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Error("unexpected endpoint")
		}
		calls.Add(1)
		fmt.Fprint(w, `{"data":[{"id":"remote"}]}`)
	}))
	defer up.Close()
	raw := strings.ReplaceAll(providersFixture, "https://example.org", up.URL)
	src, svc, _ := testModelSettings(t, raw)
	db, ctx := sqltest.Database(t)
	handler := server.New(db, server.Config{ModelSettings: svc})
	sqltest.SettingsRequest(t, handler, "GET", "/api/v1/models", "", 200)
	if _, _, err := src.Resolve(ctx, src.Catalogs.Load().Snapshot); err != nil || calls.Load() != 0 {
		t.Fatal("startup or run resolution fetched directory", err)
	}
	for _, s := range []*modelsettings.Service{svc, src.ModelService(nil)} {
		res, err := s.Snapshot(ctx, false)
		sqltest.Require(t, err)
		b, err := json.Marshal(res)
		sqltest.Require(t, err)
		if strings.Contains(string(b), "modelsFetchedAt") || !strings.Contains(string(b), "remote") {
			t.Fatal("snapshot contract")
		}
	}
	if calls.Load() != 2 {
		t.Fatal("directory survived a service restart")
	}
}

func TestTokenPlanAccountSelectsMediaRoutes(t *testing.T) {
	src, _, path := testModelSettings(t, providersFixture)
	var calls atomic.Int32
	models := map[string]string{
		"chat_completions":            "qwen3.8-flash",
		"bailian-token-plan-asr":      "qwen-audio-3.0-asr-flash",
		"bailian-token-plan-image":    "qwen-image-3.0-pro",
		"bailian-token-plan-video":    "happywan",
		"bailian-token-plan-realtime": "qwen-audio-3.0-realtime-plus",
		"bailian-token-plan-tts":      "qwen-audio-3.0-tts-plus",
	}
	service := modelsettings.New(src, func(endpoint, key string) modelsettings.ListModels {
		if endpoint == "https://example.org/v1/models" {
			return nil
		}
		if endpoint != "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1/models" || key != "fixture-plan" {
			t.Error("incorrect directory request")
		}
		return func(context.Context) ([]string, error) {
			calls.Add(1)
			ids := []string{"wan3.0-video", "text-embedding-v4"}
			for _, id := range models {
				ids = append(ids, id)
			}
			return ids, nil
		}
	}, nil, nil)
	ctx := t.Context()
	result, err := service.Create(ctx, src.Current().Revision, data.NewAccount{VendorID: "bailian_token_plan", APIKey: "fixture-plan"})
	sqltest.Require(t, err)
	snap := result.Settings
	for _, p := range result.Settings.Providers {
		if p.ID == "text" || p.ID == data.LocalProvider {
			continue
		}
		id := models[p.Protocol]
		if !slices.Contains(p.Models, modelsettings.Candidate{ID: id}) {
			t.Fatal(p)
		}
		if p.Protocol != "chat_completions" {
			snap, err = service.Set(ctx, p.Roles[0], p.ID, id, snap.Revision)
			sqltest.Require(t, err)
		}
	}
	routes := src.Catalogs.Load().Routes
	_, model, err := service.CallChoice(ctx)
	sqltest.Require(t, err)
	if routes.Config.Images.Model != "qwen-image-3.0-pro" || routes.Config.Images.Protocol != "bailian-token-plan-image" || model != "qwen-audio-3.0-realtime-plus" || routes.Call == nil || routes.ASR == nil || !routes.Config.Synthesis.Available() || calls.Load() != 1 {
		t.Fatal("media selections or directory reuse failed", calls.Load())
	}
	raw, err := os.ReadFile(path)
	sqltest.Require(t, err)
	if strings.Contains(string(raw), "models:") {
		t.Fatal("remote models persisted")
	}
}

func TestModelPresetMissingTemplates(t *testing.T) {
	raw := strings.Replace(providersFixture, "\nroles:\n", `
  plan: {protocol: chat_completions, base_url: "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1", api_key: fixture-plan-token}
roles:
`, 1)
	src, _, path := testModelSettings(t, raw)
	svc := modelsettings.New(src, func(endpoint, key string) modelsettings.ListModels {
		return func(context.Context) ([]string, error) { return []string{"qwen3.8-flash", key}, nil }
	}, nil, nil)
	snap, err := svc.Snapshot(t.Context(), false)
	sqltest.Require(t, err)
	b, err := json.Marshal(snap)
	sqltest.Require(t, err)
	after, err := os.ReadFile(path)
	sqltest.Require(t, err)
	if string(after) != raw || strings.Contains(string(b), "fixture-plan-token") {
		t.Fatal("GET changed configuration or exposed a key")
	}
	if len(snap.Providers) != 8 {
		t.Fatal(snap.Providers)
	}
	for _, p := range snap.Providers {
		if p.Protocol != "bailian-token-plan-video" {
			continue
		}
		if len(p.Models) != 5 || p.Models[0].ID != "happywan" {
			t.Fatal(p)
		}
		next, err := svc.Set(t.Context(), data.Video, p.ID, "happywan", snap.Revision)
		sqltest.Require(t, err)
		cfg := src.Catalogs.Load().Routes.Config
		if !src.VideoAvailable(t.Context()) || cfg.Videos.APIKey != "fixture-plan-token" || cfg.Videos.Model != "happywan" || next.Revision == snap.Revision || len(cfg.ModelProviders) != 3 {
			t.Fatal("atomic creation failed")
		}
		return
	}
	t.Fatal("missing video template")
}

func TestBuiltinLowEffortByRole(t *testing.T) {
	fixture := strings.Replace(presetFixture, "thinking: disabled", "thinking: enabled", 1)
	fixture = strings.Replace(fixture, "provider: mini, model: MiniMax-M4", "provider: plan, model: qwen3.8-flash", 1)
	for _, mode := range []string{"", "disabled", "default", "low"} {
		t.Run("background-"+mode, func(t *testing.T) {
			raw := fixture
			if mode != "" {
				raw = strings.Replace(raw, "background: {", "background: {thinking: "+mode+", ", 1)
			}
			src, _, _ := testModelSettings(t, raw)
			active := src.Catalogs.Load()
			want := llm.ThinkingMode(mode)
			if mode == "" {
				want = llm.ThinkingLow
			}
			for name, expected := range map[string]llm.ThinkingMode{"chat": "low", "subagent": want, "app_builder": want, "activity": "disabled"} {
				if got := active.Agents[name].Agent.Model.Thinking; got != expected {
					t.Errorf("%s got %q want %q", name, got, expected)
				}
			}
		})
	}
}

func TestPublicCapabilityDefaults(t *testing.T) {
	raw := strings.Replace(presetFixture, "provider: mini, model: MiniMax-M4", "provider: plan, model: qwen4-max", 1)
	src, _, _ := testModelSettings(t, raw)
	m, ok := src.Client.Model("plan/qwen4-max")
	if !ok || m.ContextWindow != 1000000 || !slices.Contains(m.Thinking, "low") || src.Catalogs.Load().Agents["app_builder"].Agent.Model.Thinking != "low" {
		t.Fatal(m)
	}
	if _, ok := src.Client.Model("plan/deepseek-v4.1-flash"); ok {
		t.Fatal("public metadata granted an unconfigured model")
	}
	if src.refreshCapabilities(t.Context(), "https://token-plan.cn-beijing.maas.aliyuncs.com", "qwen4-max") {
		t.Fatal("cache hit triggered download")
	}
}
