package settings

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/speech"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/modelsettings"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

const localPath = "/api/v1/models/local-speech"

func speechFixture(url string) string {
	raw := strings.Replace(providersFixture, "https://example.org", url, 1)
	return strings.Replace(raw, "model_providers:\n", fmt.Sprintf("model_providers:\n  dictation: {protocol: bailian-token-plan-asr, base_url: %q, api_key: fixture-key, models: [prior]}\n", url+"/audio"), 1) + "  speech: {provider: dictation, model: prior}\n"
}

func TestLocalSpeechSettingsHTTP(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"data":[]}`)
		case "/audio":
			if r.Header.Get("Authorization") != "Bearer fixture-key" {
				t.Error("wrong fallback credential")
			}
			fmt.Fprint(w, `{"output":{"text":"原听写"}}`)
		default:
			t.Error("unexpected route", r.URL.Path)
		}
	}))
	defer up.Close()
	source, service, path := testModelSettings(t, speechFixture(up.URL))
	db, ctx := sqltest.Database(t)
	h := server.New(db, server.Config{ModelSettings: service, ASRChoice: source.SpeechChoice})
	ask := func(method, path, body string, status int) string {
		t.Helper()
		response := sqltest.SettingsRequest(t, h, method, path, body, status)
		if strings.Contains(response, "fixture-key") || strings.Contains(response, up.URL) {
			t.Fatal("private connection returned")
		}
		return response
	}
	var initial modelsettings.Snapshot
	sqltest.Require(t, json.Unmarshal([]byte(ask("GET", modelsPath+"/settings", "", 200)), &initial))
	if initial.LocalSpeech == nil || initial.LocalSpeech.Selected || len(initial.Accounts) != 2 {
		t.Fatal("unexpected local account or selection")
	}
	if !slices.ContainsFunc(initial.Providers, func(p modelsettings.Provider) bool {
		return p.ID == data.LocalProvider && p.Available == speech.LocalSupported && p.Streaming != nil && !*p.Streaming && len(p.Models) == 1 && p.Models[0].ID == data.LocalModel
	}) {
		t.Fatal("missing candidate")
	}
	rev := initial.Revision
	choose := func(revision int64, id, model string, status int) string {
		t.Helper()
		return ask("PATCH", modelsPath+"/roles/speech", fmt.Sprintf(`{"revision":%d,"providerId":%q,"modelId":%q}`, revision, id, model), status)
	}
	if !speech.LocalSupported {
		if !strings.Contains(choose(rev, data.LocalProvider, data.LocalModel, 422), "local_speech_unsupported") {
			t.Fatal("unsupported option")
		}
		return
	}
	choose(rev, data.LocalProvider, "wrong", 400)
	ask("PUT", localPath+"/vocabulary", fmt.Sprintf(`{"revision":%d,"vocabulary":null}`, rev), 400)
	var status data.LocalSpeech
	sqltest.Require(t, json.Unmarshal([]byte(ask("PUT", localPath+"/vocabulary", fmt.Sprintf(`{"revision":%d,"vocabulary":["陈\u0000思远","Azure","azure"]}`, rev), 200)), &status))
	if status.Revision == rev || !slices.Equal(status.Vocabulary, []string{"陈思远", "Azure"}) || status.DiskBytes != 0 {
		t.Fatalf("vocabulary: %+v", status)
	}
	choose(rev, data.LocalProvider, data.LocalModel, 409)
	rev = status.Revision
	// A non-directory blocks installation deterministically, with no network.
	root := filepath.Join(filepath.Dir(path), "speech")
	sqltest.Require(t, os.WriteFile(root, []byte("blocked"), 0600))
	choose(rev, data.LocalProvider, data.LocalModel, 200)
	until := time.Now().Add(2 * time.Second)
	for service.LocalSpeech().State != data.Failed && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	sqltest.Require(t, json.Unmarshal([]byte(ask("GET", localPath, "", 200)), &status))
	if !status.Selected || status.State != data.Failed || status.Reason == "" || status.Revision == rev {
		t.Fatalf("failed selection: %+v", status)
	}
	ask("POST", localPath+"/retry", fmt.Sprintf(`{"revision":%d}`, rev), 409)
	rev = status.Revision
	if !strings.Contains(ask("DELETE", localPath+fmt.Sprintf("?revision=%d", rev), "", 422), "local_speech_in_use") {
		t.Fatal("not protected")
	}
	ask("DELETE", fmt.Sprintf("/api/v1/models/accounts/dictation?revision=%d", rev), "", 422)
	caps := ask("GET", "/api/v1/speech/capabilities", "", 200)
	if !strings.Contains(caps, `"transcriptionProvider":"dictation"`) || !strings.Contains(caps, `"transcriptionModel":"prior"`) || strings.Contains(caps, "Azure") {
		t.Fatal("incorrect effective service", caps)
	}
	room, err := db.CreateSession(ctx, chatdata.SessionInput{Title: "speech"})
	sqltest.Require(t, err)
	req := httptest.NewRequest("POST", "http://localhost/api/v1/sessions/"+room.ID+"/speech/transcriptions", strings.NewReader(strings.Repeat("a", 3200)))
	req.Header.Set("Content-Type", "application/octet-stream")
	result := httptest.NewRecorder()
	h.ServeHTTP(result, req)
	if result.Code != 200 || !strings.Contains(result.Body.String(), "原听写") {
		t.Fatal("previous service failed", result.Code)
	}
	saved, err := os.ReadFile(path)
	sqltest.Require(t, err)
	restored, restarted, _ := testModelSettings(t, string(saved))
	choice := restored.SpeechChoice()
	if choice.Provider != "dictation" || choice.Transcriber.Model() != "prior" || !slices.Equal(restarted.LocalSpeech().Vocabulary, status.Vocabulary) {
		t.Fatal("incorrect restart")
	}
	sqltest.Require(t, os.Remove(root))
	ask("POST", localPath+"/retry", fmt.Sprintf(`{"revision":%d}`, rev), 200)
	var next modelsettings.Snapshot
	sqltest.Require(t, json.Unmarshal([]byte(choose(rev, "dictation", "prior", 200)), &next))
	if next.LocalSpeech.Selected || next.Revision == rev || source.Catalogs.Load().Routes.Config.LocalSpeech.Previous.Provider != "" {
		t.Fatal("failed to switch away")
	}
	ask("DELETE", localPath+fmt.Sprintf("?revision=%d", rev), "", 409)
	ask("DELETE", localPath+fmt.Sprintf("?revision=%d", next.Revision), "", 200)
	sqltest.Require(t, os.WriteFile(path, []byte("# external edit\n"), 0600))
	ask("DELETE", localPath+fmt.Sprintf("?revision=%d", next.Revision), "", 409)
}

func TestLocalSpeechWithoutPrevious(t *testing.T) {
	if !speech.LocalSupported {
		t.Skip("Apple Silicon only")
	}
	source, service, _ := testModelSettings(t, strings.Replace(providersFixture, "https://example.org", "http://127.0.0.1:1", 1))
	db, _ := sqltest.Database(t)
	h := server.New(db, server.Config{ModelSettings: service, ASRChoice: source.SpeechChoice})
	rev := service.LocalSpeech().Revision
	sqltest.SettingsRequest(t, h, "PATCH", modelsPath+"/roles/speech", fmt.Sprintf(`{"revision":%d,"providerId":"local_qwen_asr","modelId":"Qwen3-ASR-0.6B"}`, rev), 200)
	out := sqltest.SettingsRequest(t, h, "GET", "/api/v1/speech/capabilities", "", 200)
	for _, want := range []string{`"transcriptionAvailable":false`, `"transcriptionProvider":""`, `"totalBytes":1037066542`} {
		if !strings.Contains(out, want) {
			t.Fatal(out)
		}
	}
	out = sqltest.SettingsRequest(t, h, "POST", "/api/v1/sessions/123/speech/transcriptions", "", 503)
	if !strings.Contains(out, "local_speech_preparing") || !strings.Contains(out, "downloadedBytes") {
		t.Fatal(out)
	}
}
