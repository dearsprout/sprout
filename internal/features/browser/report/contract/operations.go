package contract

import (
	agent "github.com/dearsprout/sprout/internal/runtime/agent"
)

// Operations defines the domain callbacks needed by persistence.
type Operations struct {
	FromLog func(items []agent.Item) (*Report, error)
	Parse   func(raw string) (Report, error)
}
