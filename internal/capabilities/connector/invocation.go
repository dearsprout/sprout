package connector

import (
	"context"
	"crypto/sha256"
	"encoding/json"
)

type Invocation struct {
	IgnoreOverrides bool                        `json:"-"`
	CheckPolicy     func(context.Context) error `json:"-"` // Recheck after rebuilding the plan, before launch.
	Argv            []string                    `json:"argv,omitempty"`
	InstallationID  string                      `json:"-"`
	Foreground      bool                        `json:"-"`
	Command         string                      `json:"command"`
	AccountID       string                      `json:"accountId,omitempty"`
	Arguments       json.RawMessage             `json:"arguments"`
}

type InvocationPlan struct {
	Binary string
	// ResolvedMail carries only catalog-computed approval fields. It never
	// contains file bytes, credentials, or user-interface summary text.
	ResolvedMail                   json.RawMessage `json:"-"`
	BackgroundRead                 bool
	Digest                         [sha256.Size]byte
	Mode, Method, Account, Summary string
}
