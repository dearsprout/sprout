package model

import "github.com/dearsprout/sprout/internal/runtime/llm"

var _ llm.Provider = (*Client)(nil)

// Registrations binds each endpoint and its credentials to one provider only.
func Registrations(configs map[string]Config) map[string]llm.ProviderRegistration {
	entries := make(map[string]llm.ProviderRegistration)
	for id, c := range configs {
		client := New(c)
		_, responses, _ := client.endpoint()
		reg := llm.ProviderRegistration{Provider: client, DefaultThinkingOnly: responses}
		for _, name := range c.ModelIDs() {
			spec := llm.ModelSpec{Name: name, ForceTool: true, Thinking: []llm.ThinkingMode{llm.ThinkingDefault, llm.ThinkingEnabled}}
			if name != "auto" {
				spec.Thinking = append(spec.Thinking, "disabled")
			}
			if c.AcceptsImages(name) {
				spec.Inputs = []llm.Modality{"text", "image"}
			}
			reg.Models = append(reg.Models, spec)
		}
		if len(c.Specs) > 0 {
			reg.Models = c.Specs
		}
		entries[id] = reg
	}
	return entries
}
