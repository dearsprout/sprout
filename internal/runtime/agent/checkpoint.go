package agent

import retry "github.com/dearsprout/sprout/internal/runtime/agent/retry"

// Repeated rejected calls may borrow two steps once from the same
// bounded allowance as tool discovery. Attempts and call caps still apply.
func (cp Checkpoint) StepLimit(b Budget) int {
	return max(cp.StepFloor, b.MaxSteps+min(b.MaxDiscovery, cp.DiscoverySteps+cp.ToolRepairSteps))
}

// ReopenProviderInference renews only an exhausted provider allowance. The
// caller must also check durable receipts and delivery state before committing.
// Other recovery classes and total attempt counters remain charged.
func (cp *Checkpoint) ReopenProviderInference(items []Item) bool {
	state := &cp.Inference.Recovery
	if cp.Completed || cp.InFlight != nil || len(cp.Pending) > 0 || !cp.Inference.Active ||
		cp.Inference.Visible || state.Exhausted != retry.RetryProvider {
		return false
	}
	if effects, unknown := Effects(items); len(effects) > 0 || len(unknown) > 0 {
		return false
	}
	delete(state.Used, retry.RetryProvider)
	state.Exhausted = ""
	if state.Last == retry.RetryProvider {
		state.Last = ""
	}
	return true
}
