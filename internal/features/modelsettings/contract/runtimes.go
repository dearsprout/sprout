package contract

type Selection struct {
	Runtime    string `json:"runtime,omitempty"`
	ProviderID string `json:"providerId,omitempty"`
	ModelID    string `json:"modelId,omitempty"`
	Thinking   string `json:"thinking,omitempty"`
}

// No adapter error, path or account object is part of the public contract.
type RuntimeError string

func (e RuntimeError) Error() string { return string(e) }

const (
	NotInstalled        RuntimeError = "not_installed"
	NotLoggedIn         RuntimeError = "not_logged_in"
	ProbeTimeout        RuntimeError = "probe_timeout"
	ProbeFailed         RuntimeError = "probe_failed"
	UnknownModel        RuntimeError = "model_not_found"
	UnsupportedThinking RuntimeError = "thinking_unsupported"
	UnknownThinking     RuntimeError = "thinking_unknown"
	BuiltinUnavailable  RuntimeError = "builtin_unavailable"
)
