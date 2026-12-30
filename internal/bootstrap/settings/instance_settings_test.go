package settings

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/dearsprout/sprout/internal/bootstrap/service"
	"github.com/dearsprout/sprout/internal/bootstrap/testdata/runtimetest"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/config"
	setuptools "github.com/dearsprout/sprout/internal/features/setup/tools"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

func readSettings(t *testing.T, s Instance, section string) setuptools.Settings {
	t.Helper()
	out, err := s.Settings(t.Context(), section)
	sqltest.Require(t, err)
	return out
}
func saveSetting(t *testing.T, s Instance, field, raw string) setuptools.SettingResult {
	t.Helper()
	rev := readSettings(t, s, "").Revision
	title, summary, err := s.PreviewSetting(t.Context(), rev, field, json.RawMessage(raw))
	if err != nil || title == "" || !strings.Contains(summary, "改为") {
		t.Fatalf("preview %s: %v", field, err)
	}
	out, err := s.SetSetting(t.Context(), rev, field, json.RawMessage(raw))
	if err != nil || out.NeedsRestart || out.Revision == 0 || out.Field != field {
		t.Fatalf("save %s: %v", field, err)
	}
	return out
}

func TestInstanceSettingsRedaction(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)
	raw := strings.ReplaceAll(providersFixture, "text", "private_account")
	raw = strings.ReplaceAll(raw, "file-key", "keyMarker")
	raw = strings.Replace(raw, "model_providers:\n", "model_providers:\n  audio_account: {protocol: openai-realtime, base_url: wss://example.org, api_key: callMarker}\n", 1)
	raw += `settings:
  connectors_token: connectorMarker
  sentinel_token: sentinelMarker
  connectors_origin: 'https://userMarker:passMarker@example.org/?token=queryMarker'
  connectors_executor: '{"token":"executorMarker"}'
  connectors_response_guard_executor: '{"authorization":"guardMarker"}'
  connectors_data_class_adapters: '{"account":"mappingMarker"}'
  connectors_app_id: appMarker
  apns_key_file: /tmp/keyfileMarker
  apns_team_id: teamMarker
  apns_key_id: idMarker
  apns_topic: topicMarker
  web_push_vapid_private_key: pushMarker
  web_push_vapid_subject: mailto:subjectMarker@example.org
  browser: /private/browserMarker
  browser_user_agent: '{"token":"uaMarker"}'
local_speech:
  vocabulary: ['https://accountMarker@example.org/?key=wordsMarker']
commands:
  accountMarker: {token: commandMarker}
secrets: {nameMarker: namedMarker}
runtimes:
  private_runtime: {type: codex, path: /private/pathMarker}
security:
  storage: {logs_dir: private/logMarker}
  approval:
    model: {provider: private_account, model: reviewMarker}
`
	live, _, path := testModelSettings(t, raw)
	s := Instance{LiveModels: live}
	// Settings rejected by their specialized parsers are injected at the
	// projection boundary. No fixture ever contacts an external service.
	cfg := &live.Catalogs.Load().Routes.Config
	for _, k := range []string{"NETWORK_PROXY", "CONNECTOR_SYNC_ACCOUNTS"} {
		cfg.Parameters["SPROUT_"+k] = `{"token":"` + k + `Marker"}`
	}
	cfg.ExternalAccess = &config.ExternalAccess{PublicOrigin: "https://originMarker", TokenDigestFile: "/private/digestMarker"}
	overview := readSettings(t, s, "")
	if len(overview.Items) > 0 || len(overview.Sections) < 9 {
		t.Fatal("expected compact grouped overview")
	}
	var emitted bytes.Buffer
	write := func(v any) { b, e := json.Marshal(v); sqltest.Require(t, e); emitted.Write(b) }
	write(overview)
	for section := range overview.Sections {
		result := readSettings(t, s, section)
		write(result)
		for field, f := range result.Items {
			if f.Source == "" || f.Editable && f.Allowed == "" || (f.Configured != nil) == (f.Value != nil) {
				t.Fatalf("incomplete item %s", field)
			}
			if !f.Editable {
				_, err := s.SetSetting(t.Context(), result.Revision, field, json.RawMessage(`"inputMarker"`))
				if err == nil || !strings.Contains(err.Error(), "设置页") && !strings.Contains(err.Error(), "配置文件") {
					t.Fatalf("missing read-only reason for %s", field)
				}
				emitted.WriteString(err.Error())
			}
		}
	}
	for _, field := range []string{"settings.connectors_token", "settings.network_proxy", "settings.sentinel_token", "settings.web_push_vapid_private_key", "settings.apns_key_file", "settings.browser_user_agent"} {
		f := readSettings(t, s, "settings").Items[field]
		if f.Configured == nil || !*f.Configured || f.Value != nil {
			t.Fatal("not hidden", field)
		}
	}
	_, e := s.Settings(t.Context(), "sectionMarker")
	emitted.WriteString(e.Error())
	title, summary, e := s.PreviewSetting(t.Context(), overview.Revision, "settings.browser_user_agent", json.RawMessage(`"Desktop/1"`))
	sqltest.Require(t, e)
	emitted.WriteString(title + summary)
	sqltest.Require(t, os.WriteFile(path, []byte("malformed: errorMarker"), 0600))
	_, e = s.SetSetting(t.Context(), overview.Revision, "roles.main.timeout", json.RawMessage(`"90s"`))
	if e == nil {
		t.Fatal("external change accepted")
	}
	emitted.WriteString(e.Error())
	emitted.Write(logs.Bytes())
	for _, secret := range []string{"Marker", "private_account", "audio_account", "private_runtime", "example.org", "/private/"} {
		if strings.Contains(emitted.String(), secret) {
			t.Fatal("private data in output, error, card or log")
		}
	}
}

func TestInstanceNewFieldsArePrivate(t *testing.T) {
	live, _, _ := testModelSettings(t, providersFixture)
	v, err := (Instance{LiveModels: live}).view(t.Context())
	sqltest.Require(t, err)
	future := struct {
		Token string `yaml:"new_field"`
		Code  int    `yaml:"code"`
	}{"never reveal", 123}
	v.structSettings("security", "security", "security", reflect.ValueOf(future), securityDisplay())
	for _, k := range []string{"security.new_field", "security.code"} {
		f := v.fields[k]
		if f.Editable || f.Value != nil || f.Configured == nil || !*f.Configured {
			t.Fatal(k)
		}
	}
	// Explicit projections must be reviewed when the persisted shape changes.
	for _, item := range []struct {
		v    any
		keys string
	}{
		{config.Updates{}, "mode"},
		{config.FileConfig{}, "updates version external_access local_speech runtimes roles secrets model_providers commands settings cli security"},
		{config.TurnDetectionConfig{}, "type threshold silence_duration_ms prefix_padding_ms eagerness"},
		{config.TextSelection{}, "image_input provider model thinking timeout"},
		{config.ModelConfiguration{}, "main background summary browser synthesis speech call image video"},
		{config.ModelSelection{}, "provider model"}, {config.RoleConfig{}, "runtime builtin"},
		{config.LocalSpeech{}, "previous vocabulary"},
	} {
		typ := reflect.TypeOf(item.v)
		var got []string
		for i := 0; i < typ.NumField(); i++ {
			if name, _, _ := strings.Cut(typ.Field(i).Tag.Get("yaml"), ","); name != "" {
				got = append(got, name)
			}
		}
		if strings.Join(got, " ") != item.keys {
			t.Fatalf("review settings disclosure for %s", typ)
		}
	}
}

type browserSettingsRecorder struct {
	mode, agent string
}

func (r *browserSettingsRecorder) ApplySettings(mode, agent string) { r.mode, r.agent = mode, agent }
func (*browserSettingsRecorder) Available() bool                    { return true }

func TestInstanceSettingsTypedAndLive(t *testing.T) {
	raw := strings.Replace(providersFixture, "roles:\n", `  audio: {protocol: openai-realtime, base_url: "wss://example.org/realtime", api_key: call-key}
roles:
  call: {provider: audio, model: realtime}
`, 1) + `# keep me
settings:
  browser: auto # browser note
  feed_system: |-
    {"policy":"system","controls":{"shortsPaused":true}}
`
	live, _, path := testModelSettings(t, raw)
	store, ctx := sqltest.Database(t)
	browser := &browserSettingsRecorder{}
	s := Instance{LiveModels: live, Browser: browser, Restarter: service.Restarter{Store: store}}
	first := live.Catalogs.Load()
	sqltest.Require(t, store.ConfigureFeedSystem(ctx, first.Routes.Config.FeedSystem))
	for field, input := range map[string]string{
		"settings.browser": `"/tmp/browser"`, "settings.browser_user_agent": `"line\nbreak"`, "settings.feed_system.policy": `"custom"`,
		"settings.feed_system.anchor": `"24:00"`, "settings.feed_system.controls.disabled": "true",
		"model_providers.p1.transcript_wait_ms": "30001", "model_providers.p1.barge_in_ms": `"250"`,
		"model_providers.p1.turn_detection": `{"type":"semantic_vad","threshold":0.6}`, "model_providers.p1.api_key": `"foo"`,
		"local_speech.vocabulary": `["word","WORD"]`, "roles.main.timeout": `"601s"`, "roles.main.thinking": `"high"`,
		"search.hn.weight": "101", "search.hn.enabled": "1", "search.new.enabled": "true", "search.hn.params.url": `"x"`,
	} {
		rev := readSettings(t, s, "").Revision
		if _, _, e := s.PreviewSetting(ctx, rev, field, json.RawMessage(input)); e == nil {
			t.Fatal("preview accepted", field)
		}
		if _, e := s.SetSetting(ctx, rev, field, json.RawMessage(input)); e == nil {
			t.Fatal("accepted", field)
		}
	}
	if b, _ := os.ReadFile(path); string(b) != raw {
		t.Fatal("invalid input changed file")
	}
	saveSetting(t, s, "model_providers.p1.transcript_wait_ms", "4500")
	saveSetting(t, s, "model_providers.p1.barge_in_ms", "150")
	saveSetting(t, s, "model_providers.p1.turn_detection", `{"type":"semantic_vad","eagerness":"medium"}`)
	current := live.Catalogs.Load().Routes
	audio := current.Config.ModelProviders["audio"]
	if first.Routes.Call == nil || first.Routes.Call == current.Call || first.Routes.Config.ModelProviders["audio"].BargeInMS != nil || *audio.BargeInMS != 150 || *audio.TranscriptWaitMS != 4500 || audio.TurnDetection.Eagerness != "medium" {
		t.Fatal("call snapshot")
	}
	saveSetting(t, s, "local_speech.vocabulary", `["苹果","新词"]`)
	saveSetting(t, s, "settings.browser", `"disabled"`)
	if browser.mode != "disabled" {
		t.Fatal("browser mode was not applied")
	}
	saveSetting(t, s, "settings.browser_user_agent", `"Desktop/2.0"`)
	if browser.agent != "Desktop/2.0" {
		t.Fatal("browser user agent was not applied")
	}
	saveSetting(t, s, "roles.main.thinking", `"enabled"`)
	saveSetting(t, s, "roles.main.thinking", `"disabled"`)
	saveSetting(t, s, "roles.feed.thinking", `"default"`)
	saveSetting(t, s, "settings.feed_system.anchor", `"08:35"`)
	saveSetting(t, s, "settings.feed_system.policy", `"activity"`)
	state, _, err := store.FeedSystemState(ctx)
	sqltest.Require(t, err)
	if state.Anchor != "08:35" || state.Policy != "activity" || !state.Controls.ShortsPaused {
		t.Fatal("feed hot publication")
	}
	next := live.Catalogs.Load()
	if next.Agents["chat"].Agent.Model.Thinking != llm.ThinkingDisabled || next.Routes.Config.Models.Main.Thinking != llm.ThinkingDisabled || !slices.Equal(next.Routes.Config.LocalSpeech.Vocabulary, []string{"苹果", "新词"}) || next.Routes.Config.BrowserPath != "disabled" || next.Routes.Config.BrowserUserAgent != "Desktop/2.0" {
		t.Fatal("new settings unavailable")
	}
	for _, field := range []string{"roles.main.thinking", "settings.browser", "settings.browser_user_agent", "model_providers.p1.transcript_wait_ms", "model_providers.p1.turn_detection", "model_providers.p1.barge_in_ms", "local_speech.vocabulary", "settings.feed_system.anchor", "settings.feed_system.policy"} {
		saveSetting(t, s, field, "null")
	}
	if next = live.Catalogs.Load(); next.Agents["chat"].Agent.Model.Thinking != "" || next.Routes.Config.ModelProviders["audio"].TurnDetection != nil || next.Routes.Config.BrowserPath != "" {
		t.Fatal("reset not applied")
	}
	state, _, err = store.FeedSystemState(ctx)
	sqltest.Require(t, err)
	if state.Anchor != "09:00" || state.Policy != "system" || !state.Controls.ShortsPaused {
		t.Fatal("feed reset")
	}
	b, err := os.ReadFile(path)
	sqltest.Require(t, err)
	for _, keep := range []string{"# keep me", "# browser note", "call-key", "file-key", "shortsPaused"} {
		if !bytes.Contains(b, []byte(keep)) {
			t.Fatalf("lost %s", keep)
		}
	}
}

func TestInstanceSearchAmendmentAndConflict(t *testing.T) {
	live, _, path := testModelSettings(t, providersFixture)
	s := Instance{LiveModels: live}
	old := live.Catalogs.Load()
	rev := readSettings(t, s, "").Revision
	saveSetting(t, s, "search.runtime.enabled", "false")
	if live.Catalogs.Load().search.Runtime != nil || old.search.Runtime == nil {
		t.Fatal("query snapshot changed")
	}
	if _, err := s.SetSetting(t.Context(), rev, "search.runtime.enabled", json.RawMessage("true")); err == nil {
		t.Fatal("stale amendment accepted")
	}
	saveSetting(t, s, "search.runtime.weight", "2.5")
	saveSetting(t, s, "search.runtime.enabled", "null")
	after := live.Catalogs.Load().search.Runtime
	if after == nil || after.Weight != 2.5 {
		t.Fatal("incorrect source")
	}
	saveSetting(t, s, "search.runtime.weight", "null")
	if !reflect.DeepEqual(live.Catalogs.Load().search.Runtime, old.search.Runtime) {
		t.Fatal("reset changed other fields")
	}
	dir := filepath.Join(filepath.Dir(path), "extensions", "search-sources")
	name := filepath.Join(dir, "runtime.yaml")
	b, e := os.ReadFile(name)
	sqltest.Require(t, e)
	if strings.TrimSpace(string(b)) != "id: runtime\namends: runtime" {
		t.Fatalf("unexpected amendment %q", b)
	}
	rev = readSettings(t, s, "").Revision
	sqltest.Require(t, os.WriteFile(name, append(b, []byte("# external edit\n")...), 0600))
	if _, e = s.SetSetting(t.Context(), rev, "search.runtime.weight", json.RawMessage("4")); e == nil {
		t.Fatal("clobbered concurrent edit")
	}
	if b, _ = os.ReadFile(path); string(b) != providersFixture {
		t.Fatal("changed server settings")
	}
}

func TestInstanceConcurrentSettingWriters(t *testing.T) {
	live, _, _ := testModelSettings(t, providersFixture)
	s := Instance{LiveModels: live}
	rev := readSettings(t, s, "").Revision
	var wg sync.WaitGroup
	result := make(chan error, 4)
	for i := range 4 {
		wg.Go(func() {
			_, err := s.SetSetting(t.Context(), rev, "roles.main.timeout", json.RawMessage(fmt.Sprintf(`"%ds"`, i+30)))
			result <- err
		})
	}
	wg.Wait()
	close(result)
	ok := 0
	for err := range result {
		if err == nil {
			ok++
		}
	}
	if ok != 1 {
		t.Fatal(ok)
	}
}

func TestInstanceEnvironmentOverride(t *testing.T) {
	t.Setenv("SPROUT_BROWSER", "")
	t.Setenv("SPROUT_FEED_SYSTEM", `{"anchor":"15:00"}`)
	live, _, _ := testModelSettings(t, providersFixture+"settings: {browser: auto}\n")
	s := Instance{LiveModels: live}
	for _, field := range []string{"settings.browser", "settings.feed_system.anchor", "settings.feed_system.policy"} {
		rev := readSettings(t, s, "").Revision
		if _, err := s.SetSetting(t.Context(), rev, field, json.RawMessage("null")); err == nil || !strings.Contains(err.Error(), "环境变量") {
			t.Fatal("environment override", field, err)
		}
	}
	saveSetting(t, s, "roles.main.timeout", `"10s"`)
}

func TestInstanceExternalEffort(t *testing.T) {
	bin := runtimetest.ACPFixture(t)
	raw := "version: 1\nruntimes:\n  private: {type: qoder, path: " + bin + "}\nroles:\n  main: {runtime: private, model: primary}\n"
	live, _, path := testModelSettings(t, raw)
	s := Instance{LiveModels: live}
	before := live.Catalogs.Load()
	saveSetting(t, s, "roles.main.thinking", `"low"`)
	if live.Catalogs.Load().Agents["chat"].Agent.Model.Thinking != "low" || before.Agents["chat"].Agent.Model.Thinking != "" {
		t.Fatal("effort not pinned")
	}
	prior, _ := os.ReadFile(path)
	if _, err := s.SetSetting(t.Context(), readSettings(t, s, "").Revision, "roles.main.thinking", json.RawMessage(`"high"`)); err == nil {
		t.Fatal("unsupported effort")
	}
	if b, _ := os.ReadFile(path); !bytes.Equal(b, prior) {
		t.Fatal("catalog rejection changed file")
	}
	saveSetting(t, s, "roles.main.thinking", "null")
}

func TestInstanceOverriddenRoleAndProvider(t *testing.T) {
	t.Setenv("SPROUT_ROLES", `{main: {timeout: 10s, thinking: enabled}}`)
	t.Setenv("SPROUT_MODEL_PROVIDERS", `{audio: {protocol: openai-realtime, base_url: 'wss://example.org', api_key: credential}}`)
	live, _, _ := testModelSettings(t, providersFixture, func(_ string, overrides map[string]string) {
		delete(overrides, "SPROUT_ROLES")
		delete(overrides, "SPROUT_MODEL_PROVIDERS")
	})
	s := Instance{LiveModels: live}
	for _, field := range []string{"roles.main.timeout", "roles.main.thinking", "model_providers.p1.transcript_wait_ms", "model_providers.p1.turn_detection"} {
		if _, err := s.SetSetting(t.Context(), readSettings(t, s, "").Revision, field, json.RawMessage("null")); err == nil || !strings.Contains(err.Error(), "环境变量") {
			t.Fatal("ignored override", field, err)
		}
	}
	saveSetting(t, s, "roles.summary.timeout", `"20s"`)
	saveSetting(t, s, "local_speech.vocabulary", `["新词"]`)
}

func TestInstanceSearchLayerBoundaries(t *testing.T) {
	live, _, _ := testModelSettings(t, providersFixture, func(home string, _ map[string]string) {
		for rel, raw := range map[string]string{
			"extensions/search-sources/hn.yaml":     "id: hn\namends: hn\nweight: 2 # keep\n",
			"extensions/search-sources/custom.yaml": "id: custom\nengine: hn\nverticals: [tech]\n",
			"workspace/search-sources/runtime.yaml": "id: runtime\namends: runtime\nweight: 3\n",
		} {
			path := filepath.Join(home, rel)
			sqltest.Require(t, os.MkdirAll(filepath.Dir(path), 0700))
			sqltest.Require(t, os.WriteFile(path, []byte(raw), 0600))
		}
	})
	s := Instance{LiveModels: live}
	saveSetting(t, s, "search.hn.enabled", "false")
	b, e := os.ReadFile(filepath.Join(live.Catalogs.Load().Routes.Config.Home, "extensions", "search-sources", "hn.yaml"))
	if e != nil || !strings.Contains(string(b), "weight: 2 # keep") {
		t.Fatal("lost custom weight or comment")
	}
	out := readSettings(t, s, "search")
	if out.Items["search.runtime.weight"].Editable || out.Items["search.runtime.weight"].Source != "workspace" || out.Items["search.hn.weight"].Source != "file" {
		t.Fatal("layer provenance")
	}
	for k, f := range out.Items {
		if strings.HasPrefix(k, "search.custom") && f.Editable {
			t.Fatal("editable destination")
		}
	}
}

func TestInstanceNestedBaseEditsKeepExternalSelection(t *testing.T) {
	live, _, _ := testModelSettings(t, mixedFixture)
	s := Instance{LiveModels: live}
	initial := live.Catalogs.Load().Routes.Config.ResolveRole("main")
	items := readSettings(t, s, "roles").Items
	if _, ok := items["roles.main.provider"]; ok || items["roles.main.model"].Value != "primary" || items["roles.main.builtin.model"].Value != "flash" {
		t.Fatal("external and built-in settings must be distinct")
	}
	saveSetting(t, s, "roles.main.builtin.timeout", `"40s"`)
	saveSetting(t, s, "roles.main.builtin.thinking", `"enabled"`)
	c := live.Catalogs.Load().Routes.Config
	if c.ResolveRole("main") != initial || c.Models.Main.Timeout != "40s" || c.Models.Main.Thinking != "enabled" {
		t.Fatal("base edit changed the current assignment")
	}
}
