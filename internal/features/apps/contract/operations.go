package contract

import "context"

// Operations defines the domain callbacks needed by persistence.
type Operations struct {
	MatchIcon           func(title, text, page string) string
	ValidIcon           func(string) bool
	ValidatePageScripts func(context.Context, string) error
}
