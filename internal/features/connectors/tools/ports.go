package tools

import (
	"context"
	"crypto/sha256"
	"encoding/json"

	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	"github.com/dearsprout/sprout/internal/features/connectors"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
)

type Tools struct {
	*assistantdata.Registration
	Store any
}

type Connectors interface {
	connectors.Directory
	Search(ctx context.Context, query string, localOnly bool) []connectorcontract.Match
	Callable() bool
	HasDeviceConnectors(context.Context) bool
	IsBuiltin(string) bool
	Accounts(context.Context, string) ([]connectorcontract.Account, error)
	CLICommands(context.Context, string, bool) (string, []connectorcontract.Command, error)
	Commands(context.Context, string) ([]connectorcontract.Command, error)
	PrepareInvocation(context.Context, string, connectorcontract.Invocation) (connectorcontract.InvocationPlan, error)
	InvokeApproved(context.Context, string, connectorcontract.Invocation, [sha256.Size]byte) (json.RawMessage, error)
}
