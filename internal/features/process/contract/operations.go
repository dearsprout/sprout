package contract

import (
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"

	context "context"
)

// Operations defines the domain callbacks needed by persistence.
type Operations struct {
	ModelExecReply     func(ctx context.Context, full execcontract.Result) (string, error)
	ToolReply          func(result execcontract.Result) execcontract.Result
	VerifyControlReply func(reply string) error
}
