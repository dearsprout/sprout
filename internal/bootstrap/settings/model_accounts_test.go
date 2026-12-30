package settings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/features/modelsettings"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	security "github.com/dearsprout/sprout/internal/features/safeguards"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestChatStreamUsageAccounting(t *testing.T) {
	store, ctx := sqltest.Database(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model   string
			Options map[string]bool `json:"stream_options"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !body.Options["include_usage"] {
			t.Error("missing stream usage request", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}],"usage":null}`+"\n\n")
		if body.Model == "cancel" {
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		fmt.Fprint(w, `data: {"choices":[],"usage":{"prompt_tokens":41,"completion_tokens":16,"prompt_tokens_details":{"cached_tokens":29},"completion_tokens_details":{"reasoning_tokens":10}}}`+"\n\ndata: [DONE]\n\n")
	}))
	defer upstream.Close()
	client, err := llm.NewClient(inference.Registrations(map[string]inference.Config{
		"fixture": {Endpoint: upstream.URL, Models: []string{"success", "cancel"}},
	}))
	sqltest.Require(t, err)
	client.SetObserver(modelsettings.UsageObserver(store, slog.Default()))
	ctx = llm.WithCategory(ctx, "chat")
	_, err = client.Complete(ctx, llm.Request{Model: "fixture/success"}, nil)
	sqltest.Require(t, err)
	call, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err = client.Complete(call, llm.Request{Model: "fixture/cancel"}, func(event llm.StreamEvent) error {
		if event.Kind == llm.ItemCompleted {
			cancel()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal("expected cancellation before usage", err)
	}
	for model, want := range map[string]data.Counts{
		"success": {Calls: 1, InputTokens: 41, OutputTokens: 16, CachedInputTokens: 29, ReasoningTokens: 10},
		"cancel":  {Calls: 1, Failed: 1},
	} {
		var got data.Counts
		sqltest.Require(t, store.Pool.QueryRowContext(ctx, `SELECT call_count,failure_count,input_token_count,output_token_count,cached_input_token_count,reasoning_token_count
 FROM model_usage_hours WHERE provider_id='fixture' AND model_id=? AND category='chat'`, model).Scan(
			&got.Calls, &got.Failed, &got.InputTokens, &got.OutputTokens, &got.CachedInputTokens, &got.ReasoningTokens))
		if got != want {
			t.Errorf("%s usage %+v, want %+v", model, got, want)
		}
	}
}

func TestModelAccountsHTTP(t *testing.T) {
	const oldKey = "fixture-old-key"
	const newKey = `fixture-secret'"#:,value`
	const badKey = "fixture-rejected-key"
	var probes atomic.Int32
	var requests = make(chan string, 8)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		switch r.URL.Path {
		case "/v1/models":
			probes.Add(1)
			if key == badKey {
				w.WriteHeader(403)
				fmt.Fprint(w, key)
				return
			}
			if key == "unverified" {
				w.WriteHeader(501)
				return
			}
			fmt.Fprint(w, `{"data":[{"id":"flash"},{"id":"remote"}]}`)
		case "/v1/chat/completions":
			requests <- key
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":4,"completion_tokens":3,"prompt_tokens_details":{"cached_tokens":1},"completion_tokens_details":{"reasoning_tokens":2}}}`)
		default:
			t.Error("unexpected upstream path")
		}
	}))
	defer up.Close()
	raw := strings.ReplaceAll(strings.ReplaceAll(providersFixture, "https://example.org", up.URL), "file-key", oldKey)
	raw = strings.Replace(raw, "roles:\n", fmt.Sprintf("  asr: {protocol: dashscope-asr, base_url: ws://127.0.0.1:1/ws, api_key: %s} # 保留\n  review: {protocol: systemone, base_url: http://127.0.0.1:1, model: judge}\nroles:\n", oldKey), 1)
	raw += "security:\n  content_safety: {enabled: false, provider: review}\n"
	src, _, path := testModelSettings(t, raw)
	store, ctx := sqltest.Database(t)
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	src.Client.SetObserver(modelsettings.UsageObserver(store, log))
	_, err := store.SetUserTimeZone(ctx, "Asia/Shanghai", 0)
	sqltest.Require(t, err)
	handler := server.New(store, server.Config{ModelSettings: src.ModelService(store)})
	const base = "/api/v1/models/"
	const accounts = "accounts"
	request := func(method, route string, body any, status int) string {
		t.Helper()
		var payload []byte
		if body != nil {
			payload, err = json.Marshal(body)
			sqltest.Require(t, err)
		}
		w := sqltest.ReadingRequest(ctx, handler, method, base+route, string(payload))
		out := w.Body.String()
		for _, key := range []string{"fixture-old", "fixture-secret", "fixture-rejected", up.URL} {
			if strings.Contains(out, key) || strings.Contains(logs.String(), key) {
				t.Fatal("sensitive data in response or log")
			}
		}
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s expected %d got %d: %s", method, route, status, w.Code, out)
		}
		return out
	}
	var settings modelsettings.Snapshot
	sqltest.Require(t, json.Unmarshal([]byte(request("GET", "settings", nil, 200)), &settings))
	if len(settings.Accounts) != 2 || settings.Accounts[0].ID != "asr" || settings.Accounts[1].Editable || settings.Accounts[1].Reason == "" || len(settings.Providers) != 3 {
		t.Fatal(settings)
	}
	rev := settings.Revision
	del := func(id string, revision int64, status int) string {
		return request("DELETE", fmt.Sprintf("%s/%s?revision=%d", accounts, id, revision), nil, status)
	}
	for id, want := range map[string]string{
		"asr":    "账号正在使用（主对话、后台任务、摘要、浏览）",
		"review": "账号正在使用（安全检查）",
	} {
		var failure struct{ Code, Error string }
		sqltest.Require(t, json.Unmarshal([]byte(del(id, rev, 422)), &failure))
		if failure.Code != "account_in_use" || failure.Error != want {
			t.Fatal(failure)
		}
	}
	request("GET", "usage?days=5", nil, 400)
	if out := request("GET", "usage?days=7", nil, 200); strings.Contains(out, "since") {
		t.Fatal(out)
	}
	request("GET", accounts+"/missing/quota", nil, 404)
	if out := request("GET", accounts+"/asr/quota", nil, 200); !strings.Contains(out, "unsupported") {
		t.Fatal(out)
	}
	put := func(id, key string, status int) string {
		return request("PUT", accounts+"/"+id+"/key", map[string]any{"revision": rev, "apiKey": key}, status)
	}
	put("review", newKey, 422)
	if out := put("asr", badKey, 422); !strings.Contains(out, "invalid_key") {
		t.Fatal(out)
	}
	create := func(key string, status int) string {
		return request("POST", accounts, map[string]any{"vendorId": "custom", "name": "自定义 ‘示例’", "revision": rev, "apiKey": key, "baseUrl": up.URL + "/v1", "protocol": "chat_completions", "models": []string{"new-model"}}, status)
	}
	create(badKey, 422)
	request("PUT", accounts+"/asr/key", map[string]any{"revision": rev, "apiKey": newKey, "baseUrl": up.URL}, 400)
	verify := func(want string) {
		t.Helper()
		buf, e := os.ReadFile(path)
		if e != nil || string(buf) != want {
			t.Fatal("unexpected config changes", e)
		}
	}
	verify(raw)
	pinned, _, err := src.Resolve(ctx, src.Catalogs.Load().Snapshot)
	sqltest.Require(t, err)
	before := probes.Load()
	var saved modelsettings.SavedAccount
	sqltest.Require(t, json.Unmarshal([]byte(put("asr", newKey, 200)), &saved))
	if saved.AccountID != "asr" || !saved.Verified || saved.Settings.Revision == rev || probes.Load() != before+1 {
		t.Fatal(saved, probes.Load(), before)
	}
	put("asr", oldKey, 409)
	rev = saved.Settings.Revision
	quoted, _ := json.Marshal(newKey)
	edited := strings.ReplaceAll(raw, oldKey, string(quoted))
	verify(edited)
	q := llm.Request{Model: "text/flash", Messages: []llm.Message{{Role: "user", Parts: []llm.Part{{Type: "text", Text: "test"}}}}}
	_, err = src.Client.Complete(pinned, q, nil)
	sqltest.Require(t, err)
	_, err = src.Client.Complete(ctx, q, nil)
	sqltest.Require(t, err)
	_, err = src.Client.Complete(src.Client.Pin(pinned), q, nil)
	sqltest.Require(t, err)
	if <-requests != oldKey || <-requests != newKey || <-requests != oldKey || src.mediaProvider(pinned, "asr").APIKey != oldKey || src.mediaProvider(ctx, "asr").APIKey != newKey {
		t.Fatal("wrong credential after publication")
	}
	var usage modelsettings.Usage
	sqltest.Require(t, json.Unmarshal([]byte(request("GET", "usage?days=30", nil, 200)), &usage))
	u := usage.Accounts[0]
	if usage.Since == nil || usage.TimeZone != "Asia/Shanghai" || len(u.Daily) != 30 || u.Daily[29].Calls != 3 || u.InputTokens != 12 || u.OutputTokens != 9 || u.ReasoningTokens != 6 || u.CachedInputTokens != 3 || u.Failed != 0 {
		t.Fatal(u)
	}
	for _, key := range []string{"unverified", ""} {
		saved = modelsettings.SavedAccount{}
		sqltest.Require(t, json.Unmarshal([]byte(create(key, 201)), &saved))
		if saved.Verified != (key == "") || saved.AccountID == "" || !slices.ContainsFunc(saved.Settings.Providers, func(p modelsettings.Provider) bool {
			return p.ID == saved.AccountID && p.Available && slices.Contains(p.Models, modelsettings.Candidate{ID: "new-model"})
		}) {
			t.Fatal(saved)
		}
		rev = saved.Settings.Revision
		modelsettings.UsageObserver(store, log)(llm.Call{Provider: saved.AccountID, Model: "new-model", Failed: true})
		del(saved.AccountID, rev, 200)
		rev = src.Current().Revision
		verify(edited)
		if strings.Contains(request("GET", "usage?days=7", nil, 200), "new-model") {
			t.Fatal("deleted usage returned")
		}
		var count int
		sqltest.Require(t, store.Pool.QueryRowContext(ctx, "SELECT failure_count FROM model_usage_hours WHERE provider_id=?", saved.AccountID).Scan(&count))
		if count != 1 {
			t.Fatal(count)
		}
	}
	_, err = store.Pool.ExecContext(ctx, "DROP TABLE model_usage_hours")
	sqltest.Require(t, err)
	_, err = src.Client.Complete(ctx, q, nil)
	sqltest.Require(t, err)
	if !strings.Contains(logs.String(), "写入模型用量失败") || strings.Contains(logs.String(), "fixture-") {
		t.Fatal("unsafe or missing accounting log")
	}
}

func TestModelAccountTemplates(t *testing.T) {
	for vendor, n := range map[string]int{"bailian_token_plan": 6, "bailian": 5, "openai": 4, "minimax": 1} {
		src, _, path := testModelSettings(t, providersFixture)
		var probes atomic.Int32
		service := modelsettings.New(src, func(endpoint, key string) modelsettings.ListModels {
			if endpoint == "https://example.org/v1/models" {
				return nil
			}
			return func(ctx context.Context) ([]string, error) { probes.Add(1); return []string{"fixture"}, nil }
		}, nil, nil)
		before := probes.Load()
		result, err := service.Create(t.Context(), src.Current().Revision, data.NewAccount{VendorID: vendor, APIKey: "dummy-test-value"})
		sqltest.Require(t, err)
		want := int32(1)
		if vendor == "bailian" {
			want = 0
		}
		if probes.Load() != before+want || result.Verified != (want == 1) {
			t.Fatal("expected one verification request")
		}
		raw, err := os.ReadFile(path)
		sqltest.Require(t, err)
		if strings.Contains(string(raw), "models:") {
			t.Fatal("preset account wrote models")
		}
		i := slices.IndexFunc(result.Settings.Accounts, func(a modelsettings.Account) bool { return a.ID == result.AccountID })
		if i < 0 || len(result.Settings.Accounts[i].ProviderIDs) != n || result.Settings.Accounts[i].Vendor != vendor {
			t.Fatal(vendor, result.Settings.Accounts)
		}
		for _, id := range result.Settings.Accounts[i].ProviderIDs {
			if src.Current().Connections[id].APIKey != "dummy-test-value" {
				t.Fatal("connection missing its own credential")
			}
		}
		_, err = service.Delete(t.Context(), result.Settings.Revision, result.AccountID)
		if len(result.Settings.Accounts[i].Roles) > 0 {
			if !errors.Is(err, data.ErrInUse) {
				t.Fatal("preset binding lost", err)
			}
		} else {
			sqltest.Require(t, err)
		}
	}
}

func TestModelAccountSecurityUsage(t *testing.T) {
	const secret = "private-review-fixture"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer "+secret {
			t.Error("unexpected review request")
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"{\"decision\":\"ask_user\"}"}}],"usage":{"prompt_tokens":7,"completion_tokens":3}}`)
	}))
	defer upstream.Close()
	raw := strings.ReplaceAll(strings.ReplaceAll(providersFixture, "https://example.org", upstream.URL), "file-key", secret)
	raw += "security:\n  approval:\n    model: {enabled: true, provider: text, model: reviewer}\n"
	src, _, _ := testModelSettings(t, raw)
	db, ctx := sqltest.Database(t)
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	_, reviewers, err := SecurityServices(src.Catalogs.Load().Routes.Config, log, security.Policies{}, db, modelsettings.UsageObserver(db, log), src.Client)
	sqltest.Require(t, err)
	_, err = reviewers.Website(prompt.WithSnapshot(ctx, src.Catalogs.Load().Snapshot), permissions.WebsiteReview{Origin: "https://example.org"})
	sqltest.Require(t, err)
	result, err := src.ModelService(db).Usage(ctx, 7)
	sqltest.Require(t, err)
	var category string
	sqltest.Require(t, db.Pool.QueryRowContext(ctx, `SELECT category FROM model_usage_hours WHERE model_id='reviewer'`).Scan(&category))
	if category != "approval.website_authorization" || !strings.Contains(logs.String(), "input_tokens=7") {
		t.Fatal("missing approval accounting")
	}
	if strings.Contains(logs.String(), secret) || len(result.Accounts) != 1 || result.Accounts[0].Calls != 1 || result.Accounts[0].InputTokens != 7 || result.Accounts[0].Models[0].ID != "reviewer" {
		t.Fatal("missing security model usage or leaked credentials")
	}
}
