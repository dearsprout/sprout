package config

import (
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"strings"
	"time"
)

type TextSelection struct {
	ImageInput bool             `json:"image_input,omitempty" yaml:"image_input"`
	Provider   string           `json:"provider" yaml:"provider"`
	Model      string           `json:"model" yaml:"model"`
	Thinking   llm.ThinkingMode `json:"thinking" yaml:"thinking"`
	Timeout    string           `json:"timeout" yaml:"timeout"`
}

func (p TextSelection) Validate() error {
	if !p.Thinking.Valid() || strings.TrimSpace(p.Model) != p.Model {
		return errors.New("invalid model role model or thinking (default/enabled/low/disabled)")
	}
	if p.Timeout != "" {
		d, e := time.ParseDuration(p.Timeout)
		if e != nil || d < time.Second || d > 10*time.Minute {
			return errors.New("model role timeout must be between 1s and 10m")
		}
	}
	return nil
}
func (p ModelConfiguration) TextRoles() map[string]TextSelection {
	return map[string]TextSelection{"main": p.Main, "background": p.Background, "summary": p.Summary, "browser": p.Browser}
}

// Resolve optional roles as a unit, including their thinking and time budget.
func (p ModelConfiguration) TextRole(name string) TextSelection {
	role := p.TextRoles()[name]
	if role != (TextSelection{}) {
		return role
	}
	if name == "browser" && p.Background.Provider != "" {
		return p.Background
	}
	return p.Main
}

func (c Config) validateTextModels() error {
	for name, v := range c.Models.TextRoles() {
		if v.ImageInput && name != "browser" {
			return fmt.Errorf("%s: declare image inputs in the provider model list", c.BuiltinPath(name))
		}
		if e := v.Validate(); e != nil {
			return fmt.Errorf("%s: %w", c.BuiltinPath(name), e)
		}
	}
	return nil
}
