package settings

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/speech"
	settings "github.com/dearsprout/sprout/internal/config"
	"github.com/dearsprout/sprout/internal/features/modelsettings"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	security "github.com/dearsprout/sprout/internal/security/review"
)

func declaredSpec(v settings.ModelSpec) llm.ModelSpec {
	return llm.ModelSpec{Name: v.Name, Inputs: v.Inputs, Thinking: v.Thinking, ForceTool: v.ForceTool, ContextWindow: v.ContextWindow, MaxOutputTokens: v.MaxOutputTokens}
}

func (cfg Options) textSpec(p settings.ModelProvider, name string) (llm.ModelSpec, bool) {
	if m, preset := modelsettings.PresetSpec(p.BaseURL, name); preset {
		if extra, found := cfg.Capabilities.Lookup(modelsettings.PublicProvider(p.BaseURL), name); found {
			if m.ContextWindow == 0 {
				m.ContextWindow = extra.ContextWindow
			}
			if m.MaxOutputTokens == 0 {
				m.MaxOutputTokens = extra.MaxOutputTokens
			}
			if !modelsettings.HasPresetCapabilities(p.BaseURL, name) {
				m.Inputs = extra.Inputs
				m.Thinking = extra.Thinking
			}
		}
		return m, true
	}
	for _, v := range p.Models {
		if v.Name == name {
			return declaredSpec(v), true
		}
	}
	return llm.ModelSpec{}, false
}

// An enabled switch without an explicit effort follows the role preference.
// Keep provider defaults, opt-outs and unsupported transports intact.
func effectiveBuiltin(cfg Options, name string) settings.TextSelection {
	v := cfg.BuiltinRole(name)
	if (name != "main" && name != "background") || cfg.Roles[name].Thinking == llm.ThinkingDefault || (v.Thinking != "" && v.Thinking != llm.ThinkingEnabled) {
		return v
	}
	p := cfg.ModelProviders[v.Provider]
	if spec, ok := cfg.textSpec(p, v.Model); ok && p.Protocol == "chat_completions" && slices.Contains(spec.Thinking, llm.ThinkingLow) {
		v.Thinking = llm.ThinkingLow
	}
	return v
}

func registerSpec(cfg *inference.Config, m llm.ModelSpec) {
	cfg.Models = append(cfg.Models, m.Name)
	cfg.Specs = append(cfg.Specs, m)
	if slices.Contains(m.Inputs, "image") {
		cfg.ImageInputModels = append(cfg.ImageInputModels, m.Name)
	}
}

func (c *Options) resolveModelProviders() error {

	if _, ok := c.ModelProviders[data.LocalProvider]; ok {
		return errors.New("model_providers.local_qwen_asr: 此名称留给本机听写")
	}
	if c.Models.Speech.Provider == data.LocalProvider && c.Models.Speech.Model != data.LocalModel {
		return errors.New("roles.speech: 本机听写模型无效")
	}
	c.LocalSpeech.Vocabulary = data.Vocabulary(c.LocalSpeech.Vocabulary, 32)
	c.TextProviders = map[string]inference.Config{}
	selections := c.Models.TextRoles()
	for name, r := range c.Roles {
		if !c.ResolveRole(name).External() && (r.Model != "" || r.Thinking != "") {
			selections["roles."+name] = c.BuiltinRole(name)
		}
	}
	for role, r := range selections {
		key := c.BuiltinPath(role)
		if strings.HasPrefix(role, "roles.") {
			key = role
			role = "main"
		}
		if r == (settings.TextSelection{}) {
			continue
		}
		p, ok := c.ModelProviders[r.Provider]
		if !ok || r.Model == "" || !slices.Contains(modelsettings.ProviderRoles(p.Protocol), data.Role(role)) {
			return fmt.Errorf("%s requires an explicit text provider and model", key)
		}
		if p.Protocol == "responses" && r.Thinking != "" {
			return fmt.Errorf("%s: thinking requires chat_completions", key)
		}
		cfg := c.TextProviders[r.Provider]
		cfg.APIKey = p.APIKey
		cfg.CacheControl = p.CacheControl
		cfg.Endpoint = strings.TrimRight(p.BaseURL, "/") + "/" + map[string]string{"chat_completions": "chat/completions", "responses": "responses"}[p.Protocol]
		if m, ok := c.textSpec(p, r.Model); ok {
			if r.ImageInput && !slices.Contains(m.Inputs, "image") {
				return fmt.Errorf("%s: provider does not declare image input", key)
			}
			want := r.Thinking
			if want == "" {
				want = llm.ThinkingDefault
			}
			if !(len(m.Thinking) == 0 && want == llm.ThinkingDefault) && !slices.Contains(m.Thinking, want) {
				return fmt.Errorf("%s: unsupported thinking mode", key)
			}
			if len(p.Models) == 0 {
				if !slices.Contains(cfg.Models, m.Name) {
					registerSpec(&cfg, m)
				}
			} else if len(cfg.Specs) == 0 {
				for _, v := range p.Models {
					registerSpec(&cfg, declaredSpec(v))
				}
			}
		} else if len(p.Models) > 0 {
			return fmt.Errorf("%s: requested model is not declared", key)
		} else {
			if !slices.Contains(cfg.Models, r.Model) {
				cfg.Models = append(cfg.Models, r.Model)
			}
			if r.ImageInput {
				cfg.ImageInputModels = append(cfg.ImageInputModels, r.Model)
			}
		}
		c.TextProviders[r.Provider] = cfg
	}
	// Optional specialist roles never replace the three required selections.
	for _, name := range []string{"main", "background", "summary"} {
		if len(c.TextProviders) > 0 && !c.ResolveRole(name).External() && c.Models.TextRoles()[name].Provider == "" && c.Roles[name].Model == "" {
			return errors.New("roles requires main, background and summary references")
		}
	}
	main := c.Models.Main
	if !c.ResolveRole("main").External() {
		main = c.BuiltinRole("main")
	}
	c.Model = c.TextProviders[main.Provider]
	c.Model.Model = main.Model
	for role, r := range map[string]settings.ModelSelection{"synthesis": c.Models.Synthesis, "speech": c.remoteSpeech(), "call": c.Models.Call, "image": c.Models.Image, "video": c.Models.Video} {
		if r.Provider == "" && r.Model == "" {
			continue
		}
		p, ok := c.ModelProviders[r.Provider]
		if !ok || strings.TrimSpace(r.Model) == "" || !slices.Contains(modelsettings.ProviderRoles(p.Protocol), data.Role(role)) {
			return fmt.Errorf("%s: provider/model missing or wrong protocol", c.BuiltinPath(role))
		}
		switch role {
		case "synthesis":
			var err error
			c.Synthesis, err = speech.NewSynthesis(p.BaseURL, p.APIKey, r.Model, p.Voice)
			if err != nil {
				return err
			}
		case "image":
			c.Images = inference.ImageConfig{Protocol: p.Protocol, Endpoint: p.BaseURL, APIKey: p.APIKey, Model: r.Model}
		case "video":
			c.Videos = inference.VideoConfig{Protocol: p.Protocol, Endpoint: p.BaseURL, APIKey: p.APIKey, Model: r.Model}
		}
	}
	c.ReviewProviders = map[string]string{}
	c.Security.Services = map[string]security.ModelServiceConfig{}
	for name, r := range map[string]*security.ReviewConfig{"approval": &c.Security.Approval.Model.ReviewConfig, "approval-voice": &c.Security.Approval.Voice.ReviewConfig, "network_egress": &c.Security.NetworkEgress, "content_safety": &c.Security.ContentSafety.ReviewConfig, "prompt_injection": &c.Security.PromptInjection.ReviewConfig} {
		if r.Service == "" && (!r.Enabled || name == "approval") {
			continue
		}
		p, ok := c.ModelProviders[r.Service]
		if !ok {
			return fmt.Errorf("security.%s references missing provider", name)
		}
		model := r.Model
		// Token Plan exposes both protocols under one v1 connection. Keep the same
		// endpoint and key, and select the wire format for the approval roles.
		if (name == "approval" || name == "approval-voice") && p.Protocol == "chat_completions" && model == "decision-model" {
			p.Protocol = "systemone"
		} else if p.Protocol == "systemone" {
			if model != "" {
				return fmt.Errorf("security.%s: set the System One model only on model_providers.%s", name, r.Service)
			}
			model = p.Model
		}
		if !slices.Contains([]string{"chat_completions", "responses", "systemone"}, p.Protocol) || model == "" || model == "auto" || !r.Thinking.Valid() || (p.Protocol != "chat_completions" && r.Thinking != "") {
			return fmt.Errorf("security.%s: invalid review protocol, explicit model or thinking", name)
		}
		if name == "approval-voice" && p.Protocol == "chat_completions" && r.Thinking == "" {
			r.Thinking = llm.ThinkingDisabled
		}
		spec := security.ModelServiceConfig{Protocol: p.Protocol, BaseURL: p.BaseURL, APIKey: p.APIKey, Model: model, Thinking: r.Thinking, Concurrency: p.Concurrency, QueueCapacity: p.QueueCapacity}
		// Independent policy budgets for each security domain.
		route := "policy-" + name
		c.Security.Services[route] = spec
		c.ReviewProviders[route] = r.Service
		r.Service, r.Model = route, model
	}
	if err := c.Security.Validate(); err != nil {
		return err
	}
	return c.validateAudioProviders()
}

// Generic image input (including user attachments) requires an explicit
// catalog or provider declaration. A browser-only grant is scoped to its bound worker instead.
func (c Options) AcceptsModelImages(id string) bool {
	found := false
	for _, r := range c.Models.TextRoles() {
		if r.Model == "" {
			continue
		}
		if r.Model == id || r.Provider+"/"+r.Model == id {
			found = true
			if len(c.TextProviders[r.Provider].Specs) == 0 || !c.TextProviders[r.Provider].AcceptsImages(r.Model) {
				return false
			}
		}
	}
	return found
}
