package config

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/dearsprout/sprout/internal/runtime/llm"
	"gopkg.in/yaml.v3"
)

// Each provider is one transport endpoint. Credentials never cross provider IDs.
type ModelSpec struct {
	Name            string             `yaml:"name"`
	ContextWindow   int                `yaml:"context_window"`
	MaxOutputTokens int                `yaml:"max_output_tokens"`
	Inputs          []llm.Modality     `yaml:"inputs"`
	Thinking        []llm.ThinkingMode `yaml:"thinking"`
	ForceTool       bool               `yaml:"force_tool"`
	audio           bool
}

func (m *ModelSpec) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!str" {
		m.audio = true
		m.Name = n.Value
		return nil
	}
	if n.Kind != yaml.MappingNode {
		return errors.New("invalid model declaration")
	}
	type fields ModelSpec
	raw, err := yaml.Marshal(n)
	if err != nil {
		return err
	}
	d := yaml.NewDecoder(bytes.NewReader(raw))
	d.KnownFields(true)
	return d.Decode((*fields)(m))
}

type ModelProvider struct {
	CacheControl            bool                 `yaml:"cache_control"`
	Name                    string               `yaml:"name"`
	Protocol                string               `yaml:"protocol"`
	BaseURL                 string               `yaml:"base_url"`
	APIKey                  string               `yaml:"api_key"`
	Models                  []ModelSpec          `yaml:"models"`
	Voice                   string               `yaml:"voice"`
	InputTranscriptionModel string               `yaml:"input_transcription_model"`
	TurnDetection           *TurnDetectionConfig `yaml:"turn_detection"`
	BargeInMS               *int                 `yaml:"barge_in_ms"`
	TranscriptWaitMS        *int                 `yaml:"transcript_wait_ms"`
	SupportedVoices         []string             `yaml:"supported_voices"`
	Model                   string               `yaml:"model"`
	Concurrency             int                  `yaml:"concurrency"`
	QueueCapacity           int                  `yaml:"queue_capacity"`
}
type ModelSelection struct {
	Provider string `yaml:"provider"`
	Model    string `yaml:"model"`
}
type ModelConfiguration struct {
	Main       TextSelection `yaml:"main"`
	Background TextSelection `yaml:"background"`
	Summary    TextSelection `yaml:"summary"`

	Browser   TextSelection  `yaml:"browser"`
	Synthesis ModelSelection `yaml:"synthesis"`
	Speech    ModelSelection `yaml:"speech"`
	Call      ModelSelection `yaml:"call"`
	Image     ModelSelection `yaml:"image"`
	Video     ModelSelection `yaml:"video"`
}

var modelProviderID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

func (p ModelProvider) validate(id string) error {
	if !modelProviderID.MatchString(id) {
		return errors.New("invalid model provider ID")
	}
	if !slices.Contains([]string{"chat_completions", "responses", "bailian-token-plan-asr", "bailian-token-plan-image", "bailian-token-plan-tts", "bailian-token-plan-realtime", "dashscope-asr", "dashscope-omni", "openai-realtime", "openai-asr", "systemone", "image_generation", "video_generation", "bailian-token-plan-video"}, p.Protocol) {
		return fmt.Errorf("model_providers.%s: unknown protocol", id)
	}
	if p.CacheControl && p.Protocol != "chat_completions" {
		return fmt.Errorf("model_providers.%s: cache_control requires chat_completions", id)
	}
	if p.Protocol == "systemone" {
		if strings.TrimSpace(p.Model) == "" || p.Model == "auto" || strings.TrimSpace(p.Model) != p.Model || len(p.Models) != 0 {
			return fmt.Errorf("model_providers.%s: systemone requires a single explicit model ID", id)
		}
	} else if p.Model != "" {
		return fmt.Errorf("model_providers.%s: provider-level model requires systemone", id)
	}
	if strings.ContainsAny(p.APIKey, "\r\n") {
		return fmt.Errorf("model_providers.%s: invalid credential", id)
	}
	u, e := url.Parse(p.BaseURL)
	ws := slices.Contains([]string{"bailian-token-plan-realtime", "dashscope-asr", "dashscope-omni", "openai-realtime", "openai-asr"}, p.Protocol)
	scheme := "https"
	if ws {
		scheme = "wss"
	}
	insecure := "http"
	if ws {
		insecure = "ws"
	}
	loop := false
	if u != nil {
		loop = strings.EqualFold(u.Hostname(), "localhost") || net.ParseIP(u.Hostname()).IsLoopback()
	}
	if e != nil || u.Host == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || (u.Scheme != scheme && !(loop && u.Scheme == insecure)) {
		return fmt.Errorf("model_providers.%s: invalid endpoint for protocol", id)
	}
	if p.Protocol == "systemone" && (!slices.Contains([]string{"", "/compatible-mode/v1"}, strings.TrimRight(u.Path, "/")) || u.ForceQuery) {
		return fmt.Errorf("model_providers.%s: systemone base_url must be an origin or end in /compatible-mode/v1", id)
	}
	if p.InputTranscriptionModel != "" && (strings.TrimSpace(p.InputTranscriptionModel) != p.InputTranscriptionModel || strings.ContainsAny(p.InputTranscriptionModel, "\r\n") || (p.Protocol != "openai-realtime" && p.Protocol != "dashscope-omni")) {
		return fmt.Errorf("model_providers.%s: input_transcription_model requires openai-realtime or dashscope-omni", id)
	}
	call := slices.Contains([]string{"bailian-token-plan-realtime", "dashscope-omni", "openai-realtime"}, p.Protocol)
	if p.BargeInMS != nil && (!call || *p.BargeInMS < 100 || *p.BargeInMS > 2000) {
		return fmt.Errorf("model_providers.%s: barge_in_ms requires a call provider and 100-2000 ms", id)
	}
	if p.TurnDetection != nil && !call {
		return fmt.Errorf("model_providers.%s: turn_detection requires a call provider", id)
	}
	if p.TranscriptWaitMS != nil && (!call || *p.TranscriptWaitMS < 1 || *p.TranscriptWaitMS > 30000) {
		return fmt.Errorf("model_providers.%s: transcript_wait_ms requires a call provider and 1-30000 ms", id)
	}
	if p.Concurrency < 0 || p.Concurrency > 32 || p.QueueCapacity < 0 || p.QueueCapacity > 4096 {
		return fmt.Errorf("model_providers.%s: invalid queue limits", id)
	}
	seen := map[string]bool{}
	for _, spec := range p.Models {
		m := spec.Name
		if seen[m] || spec.audio && (p.Protocol == "chat_completions" || p.Protocol == "responses") {
			return fmt.Errorf("model_providers.%s: expected unique text model declarations", id)
		}
		seen[m] = true
		if strings.TrimSpace(m) == "" || strings.TrimSpace(m) != m {
			return fmt.Errorf("model_providers.%s: invalid model ID", id)
		}
	}
	return nil
}

type TurnDetectionConfig struct {
	Type              string   `yaml:"type" json:"type"`
	Threshold         *float64 `yaml:"threshold" json:"threshold,omitempty"`
	SilenceDurationMS *int     `yaml:"silence_duration_ms" json:"silence_duration_ms,omitempty"`
	PrefixPaddingMS   *int     `yaml:"prefix_padding_ms" json:"prefix_padding_ms,omitempty"`
	Eagerness         string   `yaml:"eagerness" json:"eagerness,omitempty"`
}
