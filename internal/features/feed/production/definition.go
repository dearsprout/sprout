package production

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	runtime "github.com/dearsprout/sprout/internal/runtime/agent/retry"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

type Tool struct {
	Schema llm.Tool
	// ReplaySafe means repeating a call after interruption is safe (read-only,
	// or idempotent using the supplied stable call ID). Default is fail closed.
	ReplaySafe bool
	ReadOnly   bool
	Run        func(context.Context, rttool.Call) (string, error)
}

type Definition struct {
	ID, Role, Model, System string
	FinalInstruction        string
	// DeliveryNotice introduces FinalInstruction when an external runtime
	// receives it at the start of the stage.
	DeliveryNotice      string
	FilePath            string
	Thinking            llm.ThinkingMode
	MaxCompletionErrors int
	Input               json.RawMessage
	// Used only for a new stage. Recovery always uses its saved history.
	SeedHistory []runagent.Item
	Tools       []Tool
	// MaxCalls bounds ordinary calls; TerminalTool has one additional durable submission slot.
	MaxAttempts, MaxCalls int
	// SubmissionTurn switches to the terminal tool and appends the delivery
	// instruction after the conversation. Corrections share MaxAttempts.
	SubmissionTurn       int
	SeatLimit, Reserve   int
	Timeout              time.Duration
	RecoveryPolicy       runtime.RetryPolicy
	RecoveryInstructions map[runtime.RetryClass]string
	// Validate validates a terminal message or tool call. Invalid completion
	// becomes a private tool/model observation, allowing a bounded correction.
	Validate     func(runagent.Item) (json.RawMessage, error)
	TerminalTool string
	// DeferSubmission advertises the terminal tool only on the reserved final turn.
	DeferSubmission bool
	// Retain returns a validated document when the session exhausts this
	// stage. A nil document preserves the original failure.
	Retain func(context.Context) (json.RawMessage, error)
}

func definitionKey(d Definition) string {
	type toolContract struct {
		Schema     llm.Tool
		ReplaySafe bool
		ReadOnly   bool
	}
	schemas := make([]toolContract, len(d.Tools))
	for i, t := range d.Tools {
		schemas[i] = toolContract{t.Schema, t.ReplaySafe, t.ReadOnly}
	}
	raw, _ := json.Marshal([]any{1, d.Role, d.Model, d.System, d.FinalInstruction, d.FilePath, d.Input, schemas, d.MaxAttempts, d.MaxCalls, d.SubmissionTurn, d.TerminalTool, d.DeferSubmission, d.Thinking, d.MaxCompletionErrors, d.RecoveryPolicy, d.RecoveryInstructions})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
