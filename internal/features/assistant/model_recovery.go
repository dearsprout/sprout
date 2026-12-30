package assistant

import (
	"context"

	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	harness "github.com/dearsprout/sprout/internal/runtime/agent/retry"
)

// Inference retries have separate budgets for provider and response failures.
// These budgets are independent of exploration rounds and tool execution.
func conversationRecoveryPolicy() harness.RetryPolicy {
	return harness.RetryPolicy{
		harness.RetryProvider:     2,
		harness.RetryProtocol:     1,
		harness.RetryOutputLimit:  1,
		harness.RetryThinkingOnly: 1,
	}
}

func modelRecoveryNotice(ctx context.Context, class harness.RetryClass) string {
	switch class {
	case harness.RetryOutputLimit:
		return promptdata.Resolve(ctx, "session/output-limit-retry")
	case harness.RetryThinkingOnly:
		return promptdata.Resolve(ctx, "session/thinking-only-retry")
	}
	return ""
}
