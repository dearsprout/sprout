package settings

import (
	"fmt"
	"slices"
	"sort"

	"github.com/dearsprout/sprout/internal/adapters/realtime"
	"github.com/dearsprout/sprout/internal/adapters/speech"
	settings "github.com/dearsprout/sprout/internal/config"
)

func audioModels(p settings.ModelProvider, choice settings.ModelSelection, id string) []string {
	var models []string
	if choice.Provider == id {
		models = append(models, choice.Model)
	}
	for _, spec := range p.Models {
		m := spec.Name
		if !slices.Contains(models, m) {
			models = append(models, m)
		}
	}
	return models
}
func (c Options) providerIDs() []string {
	ids := make([]string, 0, len(c.ModelProviders))
	for id := range c.ModelProviders {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
func audioProtocol(p settings.ModelProvider, call bool) string {
	if call {
		switch p.Protocol {
		case "bailian-token-plan-realtime":
			return realtime.TokenPlanAudio
		case "dashscope-omni":
			return realtime.DashScopeOmni
		case "openai-realtime":
			return "openai-realtime"
		}
	}
	if !call {
		switch p.Protocol {
		case "bailian-token-plan-asr":
			return speech.TokenPlanASR
		case "dashscope-asr":
			return speech.DashScopeASR
		case "openai-asr":
			return speech.OpenAIASR
		}
	}
	return ""
}
func (c Options) callConfig(p settings.ModelProvider, m string) realtime.RealtimeConfig {
	cfg := realtime.RealtimeConfig{InputTranscriptionModel: p.InputTranscriptionModel, Protocol: audioProtocol(p, true), URL: p.BaseURL, APIKey: p.APIKey, Model: m, Voice: p.Voice, SupportedVoices: p.SupportedVoices, Network: c.Route}
	if p.TurnDetection != nil {
		cfg.TurnDetection = realtime.TurnDetectionConfig(*p.TurnDetection)
	}
	if p.BargeInMS != nil {
		cfg.BargeInMS = *p.BargeInMS
	}
	if p.TranscriptWaitMS != nil {
		cfg.TranscriptWaitMS = *p.TranscriptWaitMS
	}
	return cfg
}
func (c Options) asrConfig(p settings.ModelProvider, m string) speech.ASRConfig {
	return speech.ASRConfig{Protocol: audioProtocol(p, false), URL: p.BaseURL, APIKey: p.APIKey, Model: m, Network: c.Route}
}
func (c Options) validateAudioProviders() error {
	for id, p := range c.ModelProviders {
		for _, call := range []bool{false, true} {
			if audioProtocol(p, call) == "" {
				continue
			}
			choice := c.remoteSpeech()
			if call {
				choice = c.Models.Call
			}
			models := audioModels(p, choice, id)
			if call && p.TurnDetection != nil {
				if err := realtime.TurnDetectionConfig(*p.TurnDetection).Validate(audioProtocol(p, true), models); err != nil {
					return fmt.Errorf("model_providers.%s.turn_detection: %w", id, err)
				}
			}
			// Empty credentials keep unused providers unavailable; no key is borrowed.
			if p.APIKey == "" {
				continue
			}
			for _, m := range models {
				var e error
				if call {
					_, e = realtime.NewRealtimeProvider(c.callConfig(p, m))
				} else {
					_, e = speech.NewASR(c.asrConfig(p, m))
				}
				if e != nil {
					return fmt.Errorf("model_providers.%s: invalid audio configuration", id)
				}
			}
		}
	}
	return nil
}
