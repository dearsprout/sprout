package connector

import (
	"errors"
)

var (
	ErrPermissionDenied  = errors.New("connector permission denied")
	ErrApprovalRequired  = errors.New("connector method requires approval")
	ErrInvalidInvocation = errors.New("invalid connector invocation")
	ErrInvocationUnknown = errors.New("connector invocation outcome unknown")
)

type Command struct {
	BackgroundRead  bool     `json:"-"`
	ArgumentsPrompt string   `json:"-"`
	Name            string   `json:"name"`
	Method          string   `json:"method"`
	Label           string   `json:"label"`
	Permission      string   `json:"permission"`
	RequiredScopes  []string `json:"requiredScopes"`
	ArgumentsHelp   string   `json:"argumentsHelp,omitempty"`
}

type ConnectInfo struct {
	Action OAuthAction `json:"action"`
}

type OAuthAction struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}
