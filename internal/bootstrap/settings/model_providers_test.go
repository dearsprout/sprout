package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const providersFixture = `version: 1
model_providers:
  text: {protocol: chat_completions, base_url: "https://example.org/v1", api_key: file-key}
roles:
  main: {provider: text, model: flash, thinking: disabled}
  background: {provider: text, model: auto, thinking: enabled}
  summary: {provider: text, model: flash, thinking: disabled, timeout: 30s}
`

func TestModelProvidersPrecedenceAndValidation(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	if err := os.WriteFile(path, []byte(providersFixture), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SPROUT_ROLES", "{main: {model: env-flash}}")
	t.Setenv("SPROUT_MODEL_PROVIDERS", "{text: {protocol: chat_completions, base_url: 'https://env.example/v1', api_key: env-key}}")
	cfg, err := Load(home, path, nil)
	if err != nil || cfg.Models.Main.Model != "env-flash" || cfg.Models.Summary.Model != "flash" || cfg.Model.APIKey != "env-key" || !strings.HasPrefix(cfg.Model.Endpoint, "https://env.example/") {
		t.Fatal("environment override", err)
	}
	cfg, err = Load(home, path, map[string]string{"SPROUT_ROLES": "{main: {model: cli-flash}}", "SPROUT_MODEL_PROVIDERS": "{text: {protocol: chat_completions, base_url: 'https://cli.example/v1', api_key: cli-key}}"})
	if err != nil || cfg.Models.Main.Model != "cli-flash" || cfg.Model.APIKey != "cli-key" || cfg.Models.Main.Thinking != "disabled" {
		t.Fatal("CLI override", err)
	}
	for _, bad := range []string{"{main: {provider: missing}}", "{main: {thinking: false}}", "{summary: {timeout: 0s}}", "{activity: {model: x}}", "auto"} {
		if _, err := Load(home, path, map[string]string{"SPROUT_ROLES": bad}); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	for _, bad := range []string{"{text: {endpoints: {text: x}}}", "{text: {protocol: bailian-token-plan-asr, base_url: 'https://asr.example'}}", "{text: {protocol: responses, base_url: 'https://text.example'}}"} {
		if _, err := Load(home, path, map[string]string{"SPROUT_MODEL_PROVIDERS": bad}); err == nil {
			t.Fatal("accepted provider", bad)
		}
	}
}
func TestSecurityExplicitlyReferencesProviderAndModel(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	raw := providersFixture + `security:
  approval:
    model: {enabled: true, provider: text, model: review-flash, thinking: disabled}
  content_safety: {enabled: false, provider: text, model: review-full}
`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(home, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	review := cfg.Security.Services[cfg.Security.Approval.Model.Service]
	if review.Model != "review-flash" || review.APIKey != "file-key" || review.Thinking != "disabled" {
		t.Fatal("wrong review route")
	}
	if _, err := Load(home, path, map[string]string{"SPROUT_SECURITY": "{approval: {model: {provider: missing}}}"}); err == nil {
		t.Fatal("missing reference accepted")
	}
}
func TestDeclaredCapabilities(t *testing.T) {
	home := t.TempDir()
	raw := strings.Replace(providersFixture, "api_key: file-key", "models: [{name: flash, context_window: 128000, inputs: [text, image], thinking: [disabled], force_tool: true}, {name: auto, thinking: [enabled]}]", 1)
	path := filepath.Join(home, "config.yaml")
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(home, path, nil)
	if err != nil || len(c.Model.Specs) != 2 || c.Model.Specs[0].ContextWindow != 128000 || !c.AcceptsModelImages("flash") || c.AcceptsModelImages("auto") {
		t.Fatal(err)
	}
	for _, bad := range []string{"{main: {model: unknown}}", "{main: {thinking: enabled}}"} {
		if _, err := Load(home, path, map[string]string{"SPROUT_ROLES": bad}); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestSpecialistModelsAndImageDeclaration(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	if err := os.WriteFile(path, []byte(providersFixture), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(home, path, nil)
	if err != nil || c.Models.TextRole("browser") != c.Models.Background || c.AcceptsModelImages("text/auto") {
		t.Fatal(err)
	}
	raw := providersFixture + `  browser: {provider: text, model: flash, thinking: disabled, timeout: 90s, image_input: true}
`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	c, err = Load(home, path, nil)
	if err != nil || c.Models.TextRole("browser").Model != "flash" || !c.TextProviders["text"].AcceptsImages("flash") || c.AcceptsModelImages("text/flash") || c.AcceptsModelImages("flash") || c.AcceptsModelImages("text/fast") || c.AcceptsModelImages("text/auto") {
		t.Fatal(err)
	}
	for _, bad := range []string{"{browser: {provider: nonexistent}}", "{browser: {timeout: 0s}}"} {
		if _, err := Load(home, path, map[string]string{"SPROUT_ROLES": bad}); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestSproutOpsConfigExample(t *testing.T) {
	doc, err := os.ReadFile("../../../extensions/skills/sprout-operations/references/config.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, found := strings.Cut(string(doc), "```yaml\n")
	example, _, closed := strings.Cut(rest, "\n```")
	if !found || !closed {
		t.Fatal("missing sprout-operations configuration example")
	}
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	if err := os.WriteFile(path, []byte(example), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(home, path, nil); err != nil {
		t.Fatal(err)
	}
}

func TestSystemOneProvider(t *testing.T) {
	home := t.TempDir()
	for _, origin := range []string{"http://127.0.0.1:8765", "https://decision.example"} {
		cfg, err := Load(home, "", map[string]string{
			"SPROUT_MODEL_PROVIDERS": "{decision: {protocol: systemone, model: fixed, base_url: '" + origin + "', queue_capacity: 16}}",
			"SPROUT_SECURITY":        "{approval: {model: {enabled: true, provider: decision}}}",
		})
		if err != nil {
			t.Fatal(err)
		}
		review := cfg.Security.Services[cfg.Security.Approval.Model.Service]
		if review.Protocol != "systemone" || review.Model != "fixed" || review.BaseURL != origin || review.Concurrency != 1 || review.QueueCapacity != 16 {
			t.Fatalf("unexpected decision route: %+v", review)
		}
	}
	for _, bad := range []string{
		"{decision: {protocol: systemone, base_url: 'https://review.example'}}",
		"{decision: {protocol: systemone, base_url: 'https://review.example/v1', model: fixed}}",
		"{decision: {protocol: systemone, base_url: 'http://review.example', model: fixed}}",
		"{decision: {protocol: systemone, base_url: 'https://review.example', model: auto}}",
	} {
		if _, err := Load(home, "", map[string]string{"SPROUT_MODEL_PROVIDERS": bad}); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestVoiceApprovalProvider(t *testing.T) {
	home := t.TempDir()
	load := func(voice string) (Options, error) {
		return Load(home, "", map[string]string{
			"SPROUT_MODEL_PROVIDERS": "{decision: {protocol: systemone, base_url: https://fixture.example/compatible-mode/v1, model: fixed}, text: {protocol: chat_completions, base_url: https://fixture.example/compatible-mode/v1, api_key: fixture}}",
			"SPROUT_SECURITY":        "{approval: {model: {enabled: true, provider: decision}, voice: {" + voice + "}}}",
		})
	}
	for _, tc := range []struct{ cfg, protocol, model string }{
		{"", "", ""},
		{"enabled: true, provider: text, model: decision-model", "systemone", "decision-model"},
		{"enabled: true, provider: text, model: qwen3.8-flash", "chat_completions", "qwen3.8-flash"},
		{"enabled: true, provider: decision", "systemone", "fixed"},
	} {
		opts, err := load(tc.cfg)
		if err != nil {
			t.Fatal(err)
		}
		a := opts.Security.Approval
		v := opts.Security.Services[a.Voice.Service]
		if a.Model.Service == a.Voice.Service || a.Model.Model != "fixed" || a.Voice.Enabled != (tc.cfg != "") || v.Model != tc.model || v.Protocol != tc.protocol || v.Protocol == "chat_completions" && v.Thinking != "disabled" || a.Voice.Scores.AllowThreshold != .8 || a.Voice.Scores.MinMargin != .5 {
			t.Error("invalid voice review binding", tc)
		}
	}
	for _, bad := range []string{"provider: missing", "provider: text", "provider: text, model: auto", "provider: text, model: qwen3.8-flash, thinking: enabled", "provider: text, model: decision-model, inference_timeout: 9s", "provider: decision, scores: {min_margin: 1.2}"} {
		if _, err := load("enabled: true, " + bad); err == nil {
			t.Error("accepted", bad)
		}
	}
}

func TestApprovalSharesDecisionModelConnection(t *testing.T) {
	opts, err := Load(t.TempDir(), "", map[string]string{
		"SPROUT_MODEL_PROVIDERS": "{text: {protocol: chat_completions, base_url: https://fixture.example/compatible-mode/v1, api_key: fixture, concurrency: 4, queue_capacity: 16}}",
		"SPROUT_SECURITY":        "{approval: {model: {enabled: true, provider: text, model: decision-model}, voice: {enabled: true, provider: text, model: decision-model}}}",
	})
	if err != nil {
		t.Fatal(err)
	}
	a := opts.Security.Approval
	if a.Model.Service == a.Voice.Service {
		t.Fatal("approval queues must stay independent")
	}
	for _, service := range []string{a.Model.Service, a.Voice.Service} {
		got := opts.Security.Services[service]
		if got.Protocol != "systemone" || got.Model != "decision-model" || got.APIKey != "fixture" || got.Concurrency != 4 || got.QueueCapacity != 16 {
			t.Errorf("unexpected review route for %s", service)
		}
	}
}
