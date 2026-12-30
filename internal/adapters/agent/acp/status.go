package acp

import (
	"context"
	"errors"
	"slices"

	"github.com/dearsprout/sprout/internal/runtime/engine/external"
)

type option struct {
	Value, Name string
	Options     []option
}
type config struct {
	ID, Category string
	CurrentValue any
	Options      []option
}
type state struct {
	SessionID string
	Models    struct {
		CurrentModelID  string
		AvailableModels []struct{ ModelID, Name string }
	}
	ConfigOptions []config
}

func (s state) selector(category string) config {
	for _, v := range s.ConfigOptions {
		if v.Category == category || v.ID == category || category == "thought_level" && (v.ID == "reasoning_effort" || v.ID == "effort") {
			return v
		}
	}
	return config{}
}

func (c config) choices() []option {
	var out []option
	for _, v := range c.Options {
		if len(v.Options) > 0 {
			out = append(out, v.Options...)
		} else if v.Value != "" {
			out = append(out, v)
		}
	}
	return out
}

func (s state) current() string {
	if v := s.selector("model"); v.ID != "" {
		value, _ := v.CurrentValue.(string)
		return value
	}
	return s.Models.CurrentModelID
}

func (s state) efforts() []string {
	out := []string{}
	for _, v := range s.selector("thought_level").choices() {
		out = append(out, v.Value)
	}
	return out
}

// ACP efforts belong to the selected model. Do not project the default
// model's list onto the rest of the catalog.
func (s state) models(images bool) []external.Model {
	var out []external.Model
	add := func(id, name string) {
		if id == "" {
			return
		}
		m := external.Model{ID: id, Name: name, ImageInput: images}
		if id == s.current() {
			m.Default = true
			m.Efforts = s.efforts()
		}
		out = append(out, m)
	}
	for _, v := range s.selector("model").choices() {
		add(v.Value, v.Name)
	}
	if len(out) == 0 {
		for _, v := range s.Models.AvailableModels {
			add(v.ModelID, v.Name)
		}
	}
	return out
}

func (t *thread) configure(ctx context.Context, s *state, spec external.ThreadSpec) error {
	model, effort := spec.Model, string(spec.Thinking)
	spec.Opening("configure")
	set := func(c config, value string) error {
		if !slices.ContainsFunc(c.choices(), func(o option) bool { return o.Value == value }) {
			return external.Other
		}
		if c.CurrentValue == value {
			return nil
		}
		var next state
		spec.Opening("session/set_config_option")
		if err := t.call(ctx, "session/set_config_option", object{"sessionId": t.remote, "configId": c.ID, "value": value}, &next); err != nil {
			return err
		}
		s.ConfigOptions = next.ConfigOptions
		for _, v := range next.ConfigOptions {
			if v.ID == c.ID && v.CurrentValue == value {
				return nil
			}
		}
		return external.Other
	}
	if v := s.selector("model"); v.ID != "" {
		if err := set(v, model); err != nil {
			return err
		}
	} else {
		if !slices.ContainsFunc(s.Models.AvailableModels, func(o struct{ ModelID, Name string }) bool { return o.ModelID == model }) {
			return external.Other
		}
		if s.current() != model {
			spec.Opening("session/set_model")
			if err := t.call(ctx, "session/set_model", object{"sessionId": t.remote, "modelId": model}, nil); err != nil {
				return err
			}
			s.Models.CurrentModelID = model
			// Legacy set_model has no refreshed effort catalog.
			s.ConfigOptions = nil
		}
	}
	if effort != "" && effort != "default" {
		if err := set(s.selector("thought_level"), effort); err != nil {
			return err
		}
	}
	if s.current() != model {
		return external.Other
	}
	return nil
}

// Inspect uses an empty, disposable session. Neither authentication nor
// inference is initiated. Both rosters are account-specific.
func (d Driver) Inspect(ctx context.Context, _ bool) (external.Status, error) {
	return d.InspectModel(ctx, "")
}

// InspectModel selects only within a disposable session. Legacy set_model
// returns no options, so its non-current models keep an unknown effort list.
func (d Driver) InspectModel(ctx context.Context, model string) (external.Status, error) {
	var status external.Status
	t, s, err := d.open(ctx, external.ThreadSpec{Isolated: true}, &status)
	if errors.Is(err, external.NotLoggedIn) {
		return status, nil
	}
	if err != nil {
		return status, err
	}
	defer t.Close()
	status.LoggedIn = true
	status.Models = s.models(t.caps.PromptCapabilities.Image)
	if len(status.Models) == 0 {
		return status, external.Other
	}
	if model != "" && model != s.current() && s.selector("model").ID != "" {
		if i := slices.IndexFunc(status.Models, func(m external.Model) bool { return m.ID == model }); i >= 0 {
			if err := t.configure(ctx, &s, external.ThreadSpec{Model: model}); err != nil {
				return status, err
			}
			status.Models[i].Efforts = s.efforts()
		}
	}
	return status, nil
}
