package config

import (
	security "github.com/dearsprout/sprout/internal/security/review"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var testLoader Loader

func TestWebsiteDefaultConfig(t *testing.T) {
	for _, tc := range []struct {
		body             string
		enabled, invalid bool
	}{
		{"settings: {}", true, false},
		{"security:\n  approval:\n    website_defaults: {enabled: false, preset: standard}\n", false, false},
		{"security:\n  approval:\n    website_defaults: {enabled: true, preset: unknown}\n", false, true},
	} {
		t.Run(tc.body, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, "config.yaml")
			if err := os.WriteFile(path, []byte("version: 1\n"+tc.body), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := testLoader.Load(home, path, nil)
			if tc.invalid {
				if err == nil {
					t.Fatal("accepted unknown preset")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Security.Approval.WebsiteDefaults.Enabled != tc.enabled || cfg.Security.Approval.WebsiteDefaults.Preset != "standard" {
				t.Fatal(cfg.Security.Approval.WebsiteDefaults)
			}
		})
	}
}

func TestFileConfigurationPrecedenceAndSecurity(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	raw := `settings:
  listen: "127.0.0.1:18390"
model_providers:
  review: {protocol: chat_completions, base_url: "https://example.org/v1", api_key: fixture}
security:
  content_safety: {enabled: false, provider: review, model: classifier}
  network_egress: {enabled: true, provider: review, model: classifier}
`

	if err := os.WriteFile(path, []byte("version: 1\n"+raw), 0600); err != nil {
		t.Fatal(err)
	}
	// Explicit environment wins without modifying global process state in loader.
	t.Setenv("SPROUT_LISTEN", "127.0.0.1:18391")
	cfg, err := testLoader.Load(home, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "127.0.0.1:18391" || cfg.Security.Checks().Enabled(security.Request{Stage: security.Input}) || !cfg.Security.Checks().Enabled(security.Request{Stage: security.Outbound}) {
		t.Fatal(cfg.Listen, cfg.Security.Checks())
	}
	cfg, err = testLoader.Load(home, path, map[string]string{"SPROUT_LISTEN": "127.0.0.1:18392"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "127.0.0.1:18392" || os.Getenv("SPROUT_LISTEN") != "127.0.0.1:18391" {
		t.Fatal("override mutated environment")
	}
	if err := os.Unsetenv("SPROUT_LISTEN"); err != nil {
		t.Fatal(err)
	}
	cfg, err = testLoader.Load(home, path, nil)
	if err != nil || cfg.Listen != "127.0.0.1:18390" {
		t.Fatal(cfg.Listen, err)
	}
	t.Setenv("SPROUT_SECURITY", `{content_safety: {enabled: true}}`)
	cfg, err = testLoader.Load(home, path, nil)
	if err != nil || !cfg.Security.Checks().Enabled(security.Request{Stage: security.Input}) || cfg.Security.Checks().Enabled(security.Request{Stage: security.ToolCalls}) {
		t.Fatal(cfg.Security.Checks(), err)
	}
}
func TestConfigFileRejectsUnknownAndNonRegular(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.yaml")
	for _, raw := range []string{
		`null`, `[]`, `security: {checks: {web_content: null}}`, `unknown: true`, `settings: {SPROUT_TYPO: x}`, "{}\n---\n{}",
		`security: {input: false}`, `security: {checks: {tool_calls: false}}`,
		`security: {checks: {model_input: invalid}}`,
		`security: {checks: {model_input: true, model_input: false}}`,
		`settings: {listen: [a, b]}`,
		`settings: {SPROUT_LISTEN: "127.0.0.1:8780"}`,
		`settings: {sprout_listen: "127.0.0.1:8780"}`,
		`settings: {LISTEN: "127.0.0.1:8780"}`, `settings: {api_key: obsolete}`,
	} {
		if err := os.WriteFile(p, []byte("version: 1\n"+raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := testLoader.ReadConfigFile("", p); err == nil {
			t.Fatal("accepted", raw)
		}
	}
	if err := os.Chmod(p, 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := testLoader.ReadConfigFile("", p); err == nil {
		t.Fatal("accepted public file")
	}
}

func TestYAMLDefaultPathAndCLIOverlay(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SPROUT_CONFIG", "")
	raw := []byte("version: 1\nsecurity:\n  approval: {on_uncertain: block}\n")
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SPROUT_SECURITY", "{approval: {on_uncertain: human}}")
	cfg, err := testLoader.Load(home, "", map[string]string{"SPROUT_SECURITY": "{approval: {on_model_error: block}}"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Security.Approval.OnUncertain != "block" || cfg.Security.Approval.OnModelError != "block" {
		t.Fatal("CLI must replace env object, overlay file fields")
	}

	if cfg.ConfigPath != filepath.Join(home, "config.yaml") {
		t.Fatal(cfg.ConfigPath)
	}
}

func TestYAMLSettingNamesMapUniquelyToEnvironment(t *testing.T) {
	names := map[string]bool{}
	for env, name := range configurationKeys {
		if name == "" || names[name] || strings.ToLower(name) != name || strings.HasPrefix(name, "sprout_") {
			t.Fatalf("invalid or ambiguous mapping %s -> %s", env, name)
		}
		names[name] = true
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte("version: 1\nsettings:\n  "+name+": test\n"), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, _, err := testLoader.ReadConfigFile("", path)
		if err != nil || cfg.Settings[configurationKeys[env]] != "test" {
			t.Fatal(env, err)
		}
	}
}

func TestInvalidSettingsDoNotEchoPrivateValues(t *testing.T) {
	for _, raw := range []string{
		"model_providers: {decision: {unexpected: PRIVATE}}",
		"model_providers: {decision: {protocol: PRIVATE}}",
		"security: {storage: {unexpected: PRIVATE}}",
	} {
		home := t.TempDir()
		path := filepath.Join(home, "config.yaml")
		if err := os.WriteFile(path, []byte("version: 1\n"+raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := testLoader.Load(home, path, nil); err == nil || strings.Contains(err.Error(), "PRIVATE") {
			t.Fatalf("expected a redacted error, got %v", err)
		}
	}
}

func TestHTTPSSettingPrecedence(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	if err := os.WriteFile(path, []byte("version: 1\nsettings: {https: false}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SPROUT_HTTPS", "true")
	cfg, err := testLoader.Load(home, path, nil)
	if err != nil || !cfg.HTTPS {
		t.Fatal("environment override", err)
	}
	cfg, err = testLoader.Load(home, path, map[string]string{"SPROUT_HTTPS": "false"})
	if err != nil || cfg.HTTPS {
		t.Fatal("CLI override", err)
	}
	if _, err = testLoader.Load(home, path, map[string]string{"SPROUT_HTTPS": "maybe"}); err == nil {
		t.Fatal("invalid HTTPS setting accepted")
	}
}

func TestConfigVersionAndRolePaths(t *testing.T) {
	home := t.TempDir()
	p := filepath.Join(home, "config.yaml")
	for raw, reason := range map[string]string{
		"settings: {}": "缺少 version", "version: 0": "过低", "version: 2\nfuture: true": "更新 Sprout", "version: '1'": "整数",
		"version: 1\nmodel: {}": "unknown field", "version: 1\nroles: {main: {runtime: ext, provider: account, model: id}}": "roles.main.provider",
		"version: 1\nroles: {main: {builtin: {unknown: value}}}":                      "roles.main.builtin.unknown",
		"version: 1\nroles: {main: {builtin: {provider: p, model: m, timeout: 1ms}}}": "roles.main.builtin:",
	} {
		if err := os.WriteFile(p, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfigWithHome(home); err == nil || !strings.Contains(err.Error(), reason) {
			t.Errorf("expected %s, got %v", reason, err)
		}
	}
}

func TestMixedRoleBasesAndSources(t *testing.T) {
	home := t.TempDir()
	raw := `version: 1
runtimes: {other: {type: codex}}
roles:
  main: {runtime: other, model: x, thinking: low, builtin: {provider: text, model: base, timeout: 30s}}
  summary: {provider: text, model: short}
  background: {builtin: {provider: worker, model: long}}
  browser: {runtime: builtin}
  image: {runtime: other, builtin: {provider: pictures, model: still}}
`
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SPROUT_ROLES", "{main: {thinking: high, builtin: {timeout: 20s}}}")
	cfg, err := LoadConfigWithHome(home)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ResolveRole("feed").Thinking != "high" || cfg.ResolveRole("summary").External() || cfg.BuiltinRole("browser").Model != "long" || cfg.Models.Main.Provider != "text" || cfg.Models.Main.Timeout != "20s" || cfg.Models.Image.Model != "still" {
		t.Fatal("wrong model resolution")
	}
	if cfg.Source("roles.main.model") != "file" || cfg.Source("roles.main.builtin.timeout") != "env" || cfg.Source("roles.main.thinking") != "env" {
		t.Fatal("wrong configuration sources")
	}
}
