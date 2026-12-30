package settings

import (
	"strings"
	"testing"

	outbound "github.com/dearsprout/sprout/internal/adapters/network"
	settings "github.com/dearsprout/sprout/internal/config"
)

func TestAudioProvidersOnlyUseExplicitReferences(t *testing.T) {
	cfg := Options{Config: settings.Config{ModelProviders: map[string]settings.ModelProvider{
		"call": {Protocol: "bailian-token-plan-realtime", BaseURL: "wss://token-plan.cn-beijing.maas.aliyuncs.com/api-ws/v1/realtime", APIKey: "fixture"},
		"asr":  {Protocol: "bailian-token-plan-asr", BaseURL: "https://token-plan.cn-beijing.maas.aliyuncs.com/api/v1/services/aigc/multimodal-generation/generation", APIKey: "fixture"},
	}, Models: settings.ModelConfiguration{Call: settings.ModelSelection{Provider: "call", Model: "qwen-audio-3.0-realtime-plus"}, Speech: settings.ModelSelection{Provider: "asr", Model: "qwen-audio-3.0-asr-flash"}}}}
	cfg.Route, _ = outbound.New(outbound.Config{})
	routes, err := BuildModelRoutes(cfg)
	if err != nil || routes.Call == nil || routes.ASR == nil || routes.ASR.Streaming() {
		t.Fatal(err)
	}
	delete(cfg.ModelProviders, "call")
	cfg.Models.Call = settings.ModelSelection{}
	routes, err = BuildModelRoutes(cfg)
	if err != nil || routes.Call != nil {
		t.Fatal("invented audio provider", err)
	}
}

func TestCallProviderTurnDetectionConfig(t *testing.T) {
	const providers = `open:
  protocol: openai-realtime
  base_url: wss://example.org/open
  barge_in_ms: 425
  transcript_wait_ms: 1750
  turn_detection: {type: semantic_vad, eagerness: medium}
omni:
  protocol: dashscope-omni
  base_url: wss://example.org/omni
  models: [qwen3.8-omni-flash-realtime]
  turn_detection: {type: semantic_vad, threshold: 0.7, silence_duration_ms: 1200, prefix_padding_ms: 350}
plan:
  protocol: bailian-token-plan-realtime
  base_url: wss://example.org/plan
  turn_detection: {type: smart_turn_v2, threshold: 0.65}
`
	home := t.TempDir()
	load := func(raw string) (Options, error) {
		return Load(home, "", map[string]string{"SPROUT_MODEL_PROVIDERS": raw})
	}
	cfg, err := load(providers)
	if err != nil {
		t.Fatal(err)
	}
	open := cfg.callConfig(cfg.ModelProviders["open"], "model")
	omni := cfg.callConfig(cfg.ModelProviders["omni"], "qwen3.8-omni-flash-realtime")
	plan := cfg.callConfig(cfg.ModelProviders["plan"], "qwen-audio-3.0-realtime-plus")
	if open.BargeInMS != 425 || plan.BargeInMS != 0 || open.TranscriptWaitMS != 1750 || open.TurnDetection.Eagerness != "medium" ||
		*omni.TurnDetection.SilenceDurationMS != 1200 || *omni.TurnDetection.PrefixPaddingMS != 350 ||
		*plan.TurnDetection.Threshold != 0.65 || plan.TurnDetection.Type != "smart_turn_v2" || plan.TranscriptWaitMS != 0 {
		t.Fatal("mixed provider settings")
	}
	for _, pair := range [][2]string{
		{"425", "99"}, {"425", "2001"}, {"1750", "0"}, {"1750", "30001"}, {"eagerness: medium", "eagerness: fast"},
		{"eagerness: medium", "threshold: 0.5"}, {"openai-realtime", "openai-asr"},
		{"1200", "199"}, {"350", "-1"}, {"0.7", "1.1"}, {"0.65", ".nan"},
		{"smart_turn_v2", "semantic_vad"}, {"smart_turn_v2", "smart_turn_v2, silence_duration_ms: 1000"},
		{"smart_turn_v2", "server_vad, prefix_padding_ms: 300"}, {"qwen3.8-omni-flash-realtime", "qwen-omni-turbo-realtime"},
		{"prefix_padding_ms", "prefix_padding"}, {"type: semantic_vad, eagerness: medium", "type: server_vad, threshold: -0.1"},
	} {
		if _, err := load(strings.Replace(providers, pair[0], pair[1], 1)); err == nil {
			t.Errorf("accepted %v", pair)
		}
	}
}
