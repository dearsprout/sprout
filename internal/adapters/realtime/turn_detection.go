package realtime

import (
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"

	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"strings"
)

// TurnDetectionConfig keeps explicit zero thresholds and padding distinct from
// omitted settings. Only fields supported by the selected mode go on the wire.
type TurnDetectionConfig struct {
	Type              string   `yaml:"type" json:"type"`
	Threshold         *float64 `yaml:"threshold" json:"threshold,omitempty"`
	SilenceDurationMS *int     `yaml:"silence_duration_ms" json:"silence_duration_ms,omitempty"`
	PrefixPaddingMS   *int     `yaml:"prefix_padding_ms" json:"prefix_padding_ms,omitempty"`
	Eagerness         string   `yaml:"eagerness" json:"eagerness,omitempty"`
}

type turnDetection struct {
	TurnDetectionConfig
	CreateResponse    *bool `json:"create_response,omitempty"`
	InterruptResponse *bool `json:"interrupt_response,omitempty"`
}

func (cfg TurnDetectionConfig) Validate(protocol string, models []string) error {
	if len(models) == 0 {
		_, err := cfg.resolve(protocol, "")
		return err
	}
	for _, model := range models {
		if _, err := cfg.resolve(protocol, model); err != nil {
			return err
		}
	}
	return nil
}

// Effective returns the negotiated input settings without transport flags.
func (cfg TurnDetectionConfig) Effective(protocol, model string) (TurnDetectionConfig, error) {
	d, err := cfg.resolve(protocol, model)
	if err != nil {
		return TurnDetectionConfig{}, err
	}
	return d.TurnDetectionConfig, nil
}

func (cfg TurnDetectionConfig) resolve(protocol, model string) (*turnDetection, error) {
	if cfg.Type == "" {
		cfg.Type = "server_vad"
	}
	omni, tokenPlan := protocol == DashScopeOmni, protocol == TokenPlanAudio
	automatic := false
	d := &turnDetection{TurnDetectionConfig: cfg}
	// Only OpenAI documents both switches on session.update. Omni shows
	// these in example acknowledgements but does not promise they are writable.
	if !omni && !tokenPlan {
		d.CreateResponse, d.InterruptResponse = &automatic, &automatic
	}
	switch cfg.Type {
	case "server_vad":
	case "semantic_vad":
		if tokenPlan {
			return nil, errors.New("Token Plan uses smart_turn or smart_turn_v2")
		}
		if !omni {
			if cfg.Threshold != nil || cfg.SilenceDurationMS != nil || cfg.PrefixPaddingMS != nil {
				return nil, errors.New("OpenAI semantic_vad accepts eagerness only")
			}
			switch cfg.Eagerness {
			case "":
				d.Eagerness = "low"
			case "low", "medium", "high", "auto":
			default:
				return nil, errors.New("invalid semantic_vad eagerness")
			}
			return d, nil
		}
		if model != "" && !strings.HasPrefix(model, "qwen3.8-omni-flash-realtime") &&
			!strings.HasPrefix(model, "qwen3.5-omni-plus-realtime") && !strings.HasPrefix(model, "qwen3.5-omni-flash-realtime") {
			return nil, errors.New("semantic_vad requires a supported Qwen Omni realtime model")
		}
	case "smart_turn", "smart_turn_v2":
		if !tokenPlan || cfg.SilenceDurationMS != nil {
			return nil, errors.New("smart turn requires Token Plan and no silence_duration_ms")
		}
	default:
		return nil, errors.New("unsupported turn detection type")
	}
	if cfg.Eagerness != "" {
		return nil, errors.New("eagerness requires OpenAI semantic_vad")
	}
	threshold := 0.6
	if cfg.Threshold != nil {
		threshold = *cfg.Threshold
	}
	minimum := 0.0
	if omni || tokenPlan {
		minimum = -1
	}
	if math.IsNaN(threshold) || threshold < minimum || threshold > 1 {
		return nil, errors.New("invalid turn detection threshold")
	}
	d.Threshold = &threshold
	if !tokenPlan || cfg.Type == "server_vad" {
		silence := 1100
		if cfg.SilenceDurationMS != nil {
			silence = *cfg.SilenceDurationMS
		}
		if silence < 200 || silence > 6000 {
			return nil, errors.New("silence_duration_ms must be 200-6000")
		}
		d.SilenceDurationMS = &silence
	}
	// Qwen-Audio automatically interrupts in VAD mode. Its WebSocket API
	// exposes neither padding nor the two automatic response switches.
	if tokenPlan {
		if cfg.PrefixPaddingMS != nil {
			return nil, errors.New("Token Plan does not expose prefix_padding_ms")
		}
	} else {
		padding := 300
		if cfg.PrefixPaddingMS != nil {
			padding = *cfg.PrefixPaddingMS
		}
		if padding < 0 || padding > 2000 {
			return nil, errors.New("prefix_padding_ms must be 0-2000")
		}
		d.PrefixPaddingMS = &padding
	}
	return d, nil
}

func (p *RealtimeProvider) detection(mode contract.Mode) *turnDetection {
	if mode == contract.ModeVAD {
		return p.turnDetection
	}
	return nil
}

func matchesSetting[T comparable](want, got *T) bool {
	return want == nil || got != nil && *want == *got
}

func (want *turnDetection) matches(got *turnDetection) bool {
	if want == nil || got == nil {
		return want == got
	}
	return want.Type == got.Type && want.Eagerness == got.Eagerness &&
		(want.Threshold == nil || got.Threshold != nil && math.Abs(*want.Threshold-*got.Threshold) < 1e-6) &&
		matchesSetting(want.SilenceDurationMS, got.SilenceDurationMS) &&
		matchesSetting(want.PrefixPaddingMS, got.PrefixPaddingMS) &&
		matchesSetting(want.CreateResponse, got.CreateResponse) &&
		matchesSetting(want.InterruptResponse, got.InterruptResponse)
}

func (p *RealtimeProvider) verifyDetection(mode contract.Mode, got *turnDetection) bool {
	protocol := p.protocol
	if protocol == "" {
		protocol = "openai-realtime"
	}
	want := p.detection(mode)
	if want == nil && got == nil {
		return true
	}
	// Never let both sides create a response, or let neither side do it.
	// Automatic providers may omit their fixed defaults.
	if want == nil || got == nil || want.Type != got.Type ||
		!matchesSetting(want.CreateResponse, got.CreateResponse) ||
		!matchesSetting(want.InterruptResponse, got.InterruptResponse) ||
		want.CreateResponse == nil && got.CreateResponse != nil && !*got.CreateResponse ||
		want.InterruptResponse == nil && got.InterruptResponse != nil && !*got.InterruptResponse {
		slog.Warn("voice turn detection acknowledgement rejected", "protocol", protocol, "mode", mode)
		return false
	}
	// Only validated scalar settings. Never log the session, URL or credentials.
	raw, _ := json.Marshal(got)
	if !want.matches(got) {
		sent, _ := json.Marshal(want)
		slog.Warn("voice turn detection acknowledgement differs", "protocol", protocol, "sent", string(sent), "turn_detection", string(raw))
		return true
	}
	slog.Info("voice turn detection verified", "protocol", protocol, "turn_detection", string(raw))
	return true
}

// Context refreshes also receive session.updated. Inspect only the detection
// fields of these acknowledgements and keep them off the public media wire.
type detectionUpdate struct {
	Session struct {
		TurnDetection *turnDetection `json:"turn_detection"`
		Audio         struct {
			Input struct {
				TurnDetection *turnDetection `json:"turn_detection"`
			} `json:"input"`
		} `json:"audio"`
	} `json:"session"`
}

func (p *RealtimeProvider) verifyUpdate(mode contract.Mode, update detectionUpdate) bool {
	if p.usesQwenAudioWire() {
		return p.verifyDetection(mode, update.Session.TurnDetection)
	}
	return p.verifyDetection(mode, update.Session.Audio.Input.TurnDetection)
}
