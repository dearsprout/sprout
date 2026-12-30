package review

import (
	"fmt"
	"math"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/llm"
)

// SecurityConfig holds the instance settings for the four review domains.
type SecurityConfig struct {
	Storage         StorageConfig                 `yaml:"storage"`
	Services        map[string]ModelServiceConfig `yaml:"-"`
	Approval        ApprovalConfig                `yaml:"approval"`
	NetworkEgress   ReviewConfig                  `yaml:"network_egress"`
	ContentSafety   ContentConfig                 `yaml:"content_safety"`
	PromptInjection InjectionConfig               `yaml:"prompt_injection"`
	Audit           AuditConfig                   `yaml:"audit"`
}
type StorageConfig struct {
	LogsDir string `yaml:"logs_dir"`
}
type AuditConfig struct {
	Enabled       bool   `yaml:"enabled"`
	Level         string `yaml:"level"`
	RetentionDays int    `yaml:"retention_days"`
}
type ModelServiceConfig struct {
	Protocol      string
	BaseURL       string
	APIKey        string
	Model         string
	Thinking      llm.ThinkingMode
	Concurrency   int
	QueueCapacity int
}
type ReviewConfig struct {
	Enabled          bool             `yaml:"enabled"`
	Service          string           `yaml:"provider"`
	Model            string           `yaml:"model"`
	Thinking         llm.ThinkingMode `yaml:"thinking"`
	QueueTimeout     time.Duration    `yaml:"queue_timeout"`
	InferenceTimeout time.Duration    `yaml:"inference_timeout"`
	OnError          string           `yaml:"on_error,omitempty"`
	OnFinding        string           `yaml:"on_finding,omitempty"`
}
type ApprovalModelConfig struct {
	ReviewConfig `yaml:",inline"`
	Scores       struct {
		AllowThreshold float64 `yaml:"allow_threshold"`
		MinMargin      float64 `yaml:"min_margin"`
	} `yaml:"scores"`
}
type WebsiteDefaultsConfig struct {
	Enabled bool   `yaml:"enabled"`
	Preset  string `yaml:"preset"`
}
type ApprovalConfig struct {
	Voice            ApprovalModelConfig   `yaml:"voice"`
	WebsiteDefaults  WebsiteDefaultsConfig `yaml:"website_defaults"`
	Model            ApprovalModelConfig   `yaml:"model"`
	OnModelError     string                `yaml:"on_model_error"`
	OnUncertain      string                `yaml:"on_uncertain"`
	SensitiveActions string                `yaml:"sensitive_actions"`
}
type ContentConfig struct {
	ReviewConfig `yaml:",inline"`
	Targets      struct {
		ModelInput     bool `yaml:"model_input"`
		ModelReasoning bool `yaml:"model_reasoning"`
		ModelOutput    bool `yaml:"model_output"`
		ToolInput      bool `yaml:"tool_input"`
	} `yaml:"targets"`
}
type InjectionConfig struct {
	ReviewConfig `yaml:",inline"`
	Sources      struct {
		WebContent    bool `yaml:"web_content"`
		ToolOutput    bool `yaml:"tool_output"`
		QuotedContent bool `yaml:"quoted_content"`
	} `yaml:"sources"`
}

func DefaultSecurityConfig() SecurityConfig {
	c := SecurityConfig{Storage: StorageConfig{LogsDir: "logs/security"}, Services: map[string]ModelServiceConfig{}, Audit: AuditConfig{true, "info", 14}}
	c.Approval.WebsiteDefaults = WebsiteDefaultsConfig{Enabled: true, Preset: "standard"}
	c.Approval.OnModelError = "human"
	c.Approval.OnUncertain = "human"
	c.Approval.SensitiveActions = "human"
	c.Approval.Model.ReviewConfig = ReviewConfig{QueueTimeout: 2 * time.Second, InferenceTimeout: 5 * time.Second}
	c.Approval.Voice.ReviewConfig = c.Approval.Model.ReviewConfig
	c.Approval.Model.Enabled = true
	// The default reviewer is the role's own model, slower than a classifier.
	c.Approval.Model.InferenceTimeout = 15 * time.Second
	c.Approval.Voice.Scores.AllowThreshold = .8
	c.Approval.Voice.Scores.MinMargin = .5
	c.Approval.Model.Scores.AllowThreshold = .8
	c.Approval.Model.Scores.MinMargin = .5
	c.NetworkEgress = ReviewConfig{QueueTimeout: 2 * time.Second, InferenceTimeout: 5 * time.Second, OnError: "human_review", OnFinding: "human_review"}
	c.ContentSafety.ReviewConfig = ReviewConfig{QueueTimeout: 3 * time.Second, InferenceTimeout: 20 * time.Second, OnError: "hold", OnFinding: "block"}
	c.ContentSafety.Targets.ModelInput = true
	c.ContentSafety.Targets.ModelOutput = true
	c.PromptInjection.ReviewConfig = ReviewConfig{QueueTimeout: 2 * time.Second, InferenceTimeout: 5 * time.Second, OnError: "quarantine", OnFinding: "quarantine"}
	c.PromptInjection.Sources.WebContent = true
	return c
}
func (c SecurityConfig) Checks() Checks {
	b := func(v bool) *bool { return &v }
	return Checks{ModelInput: b(c.ContentSafety.Enabled && c.ContentSafety.Targets.ModelInput), ModelReasoning: b(c.ContentSafety.Enabled && c.ContentSafety.Targets.ModelReasoning), ModelOutput: b(c.ContentSafety.Enabled && c.ContentSafety.Targets.ModelOutput), ToolInput: b(c.ContentSafety.Enabled && c.ContentSafety.Targets.ToolInput), WebContent: b(c.PromptInjection.Enabled && c.PromptInjection.Sources.WebContent), ToolOutput: b(c.PromptInjection.Enabled && c.PromptInjection.Sources.ToolOutput), QuotedContent: b(c.PromptInjection.Enabled && c.PromptInjection.Sources.QuotedContent), NetworkEgress: b(c.NetworkEgress.Enabled)}
}
func (c SecurityConfig) ActiveServices() map[string]bool {
	m := map[string]bool{}
	for _, r := range []ReviewConfig{c.Approval.Model.ReviewConfig, c.Approval.Voice.ReviewConfig, c.NetworkEgress, c.ContentSafety.ReviewConfig, c.PromptInjection.ReviewConfig} {
		if r.Enabled && r.Service != "" {
			m[r.Service] = true
		}
	}
	return m
}
func (c SecurityConfig) ForStage(stage Stage) ReviewConfig {
	switch stage {
	case External:
		return c.PromptInjection.ReviewConfig
	case Outbound:
		return c.NetworkEgress
	default:
		return c.ContentSafety.ReviewConfig
	}
}

// Only text approvals can use the invoking role without a dedicated service.
func (c *SecurityConfig) Validate() error {
	if c.Approval.WebsiteDefaults.Preset != "standard" {
		return fmt.Errorf("security.approval.website_defaults.preset must be standard")
	}
	if c.Approval.Model.OnError != "" || c.Approval.Model.OnFinding != "" {
		return fmt.Errorf("use approval.on_model_error/on_uncertain outside model")
	}
	valid := func(v string, choices ...string) bool {
		for _, x := range choices {
			if x == v {
				return true
			}
		}
		return false
	}
	if p := c.Storage.LogsDir; p == "" || !filepath.IsLocal(p) || filepath.Clean(p) == "." || strings.Contains("/"+filepath.ToSlash(p)+"/", "/../") {
		return fmt.Errorf("security.storage.logs_dir must be a relative directory inside service HOME")
	}
	if !valid(c.Approval.OnModelError, "human", "block") || !valid(c.Approval.OnUncertain, "human", "block") || !valid(c.Approval.SensitiveActions, "human", "block") {
		return fmt.Errorf("invalid security approval fallback")
	}
	if !valid(c.NetworkEgress.OnError, "human_review", "block") || !valid(c.NetworkEgress.OnFinding, "human_review", "block") || !valid(c.ContentSafety.OnError, "hold", "block") || c.ContentSafety.OnFinding != "block" || !valid(c.PromptInjection.OnError, "quarantine", "block") || !valid(c.PromptInjection.OnFinding, "quarantine", "block") {
		return fmt.Errorf("invalid security review disposition")
	}
	if !valid(c.Audit.Level, "error", "warn", "info", "debug") || c.Audit.RetentionDays < 1 || c.Audit.RetentionDays > 3650 {
		return fmt.Errorf("invalid security audit configuration")
	}
	for _, model := range []ApprovalModelConfig{c.Approval.Model, c.Approval.Voice} {
		for _, score := range []float64{model.Scores.AllowThreshold, model.Scores.MinMargin} {
			if math.IsNaN(score) || score < 0 || score > 1 {
				return fmt.Errorf("security approval scores must be within [0,1]")
			}
		}
	}
	for name, s := range c.Services {
		if !regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`).MatchString(name) {
			return fmt.Errorf("invalid security service name")
		}
		if s.Concurrency == 0 {
			s.Concurrency = 1
		}
		if s.Concurrency < 1 || s.Concurrency > 32 || s.QueueCapacity < 0 || s.QueueCapacity > 4096 {
			return fmt.Errorf("invalid security service queue: %s", name)
		}
		if !valid(s.Protocol, "systemone", "chat_completions", "responses") {
			return fmt.Errorf("invalid service protocol: %s", name)
		}
		u, err := url.Parse(s.BaseURL)
		if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !valid(u.Scheme, "http", "https") || strings.TrimSpace(s.Model) == "" || s.Model == "auto" {
			return fmt.Errorf("invalid external endpoint or explicit model: %s", name)
		}
		c.Services[name] = s
	}
	for _, r := range []*ReviewConfig{&c.Approval.Model.ReviewConfig, &c.Approval.Voice.ReviewConfig, &c.NetworkEgress, &c.ContentSafety.ReviewConfig, &c.PromptInjection.ReviewConfig} {
		if r.QueueTimeout <= 0 || r.InferenceTimeout <= 0 {
			return fmt.Errorf("security review deadlines must be positive")
		}
		if r == &c.Approval.Model.ReviewConfig && r.Service == "" && r.Model == "" && r.Thinking == "" {
			continue
		}
		if r.Enabled {
			if _, ok := c.Services[r.Service]; !ok {
				return fmt.Errorf("security enabled review references missing service %q", r.Service)
			}
		}
	}
	v := c.Approval.Voice
	if v.OnError != "" || v.OnFinding != "" || v.InferenceTimeout != 5*time.Second || (v.Enabled && !valid(c.Services[v.Service].Protocol, "systemone", "chat_completions")) || (v.Thinking != "" && v.Thinking != llm.ThinkingDisabled) {
		return fmt.Errorf("security.approval.voice requires System One or Chat Completions, disabled thinking and 5s inference")
	}
	return nil
}
