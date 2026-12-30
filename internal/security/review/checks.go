package review

// Nil means enabled. Explicit false disables only model review, never authority.
type Checks struct {
	ModelInput     *bool `json:"model_input,omitempty" yaml:"model_input,omitempty"`
	ModelReasoning *bool `json:"model_reasoning,omitempty" yaml:"model_reasoning,omitempty"`
	ModelOutput    *bool `json:"model_output,omitempty" yaml:"model_output,omitempty"`
	ToolInput      *bool `json:"tool_input,omitempty" yaml:"tool_input,omitempty"`
	ToolOutput     *bool `json:"tool_output,omitempty" yaml:"tool_output,omitempty"`
	WebContent     *bool `json:"web_content,omitempty" yaml:"web_content,omitempty"`
	QuotedContent  *bool `json:"quoted_content,omitempty" yaml:"quoted_content,omitempty"`
	NetworkEgress  *bool `json:"network_egress,omitempty" yaml:"network_egress,omitempty"`
}

func (c Checks) Enabled(r Request) bool {
	var v *bool
	switch r.Stage {
	case Input:
		v = c.ModelInput
	case ToolCalls:
		v = c.ToolInput
	case Generated:
		if r.Generated != nil && r.Generated.Reasoning {
			v = c.ModelReasoning
		} else {
			v = c.ModelOutput
		}
	case External:
		if r.External != nil {
			switch r.External.Source {
			case WebSource:
				v = c.WebContent
			case ToolSource:
				v = c.ToolOutput
			case QuotedSource:
				v = c.QuotedContent
				// Missing/unknown provenance remains checked, never treated as trusted.
			}
		}
	case Outbound:
		v = c.NetworkEgress
	}
	return v == nil || *v
}
