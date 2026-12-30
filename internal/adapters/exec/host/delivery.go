package host

import hostport "github.com/dearsprout/sprout/internal/capabilities/sandbox/host"

import (
	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
)

import (
	"context"
	"errors"
	"sort"
)

// Deliver transfers the durable outbox. A receiver must commit its receipt (or
// a durable cancellation discard) before returning nil. Retrying a failed Ack
// therefore repeats delivery, never execution. No output-consumption cursor is
// involved. The host's lifetime supervisor calls this on terminal notifications
// and at startup; it does not depend on a live model tool call.
func (m *Manager) Deliver(ctx context.Context, receiver hostport.Receiver) error {
	m.mu.Lock()
	var pending []hostport.Completion
	for _, p := range m.processes {
		if !p.r.Acknowledged && p.r.Result.Status != "running" && p.err == nil {
			pending = append(pending, hostport.Completion{Owner: p.r.Owner, Result: m.result(p)})
		}
	}
	m.mu.Unlock()
	sort.Slice(pending, func(i, j int) bool { return pending[i].Result.SessionID < pending[j].Result.SessionID })
	var failures []error
	for _, c := range pending {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := receiver.ReceiveProcessCompletion(ctx, c); err != nil {
			failures = append(failures, err)
			continue
		}
		if err := m.Ack(c.Owner, c.Result.SessionID); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// ProcessID is the deterministic session identifier of an admitted exec. It is
// also used by the receiver to reject mismatched owner/result envelopes.

// Outcome reads the durable action result for runtime reconciliation. Unlike
// model-facing list/log, it can read a cleared but unacknowledged receipt.
func (m *Manager) Outcome(owner hostport.Owner) (execcontract.Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return execcontract.Result{}, execcontract.ErrUnavailable
	}
	p := m.processes[hostport.ProcessID(owner)]
	if p == nil {
		return execcontract.Result{}, execcontract.ErrNotFound
	}
	return m.result(p), p.err
}

// PendingStops survives a failed/ambiguous runtime transaction independently of
// database availability. Kill records the intent before interrupting the tree.
func (m *Manager) PendingStops() []hostport.Owner {
	m.mu.Lock()
	defer m.mu.Unlock()
	var owners []hostport.Owner
	if m.closed {
		return owners
	}
	for _, p := range m.processes {
		if p.r.StopRequested && p.r.Result.Status == "running" {
			owners = append(owners, p.r.Owner)
		}
	}
	sort.Slice(owners, func(i, j int) bool { return hostport.ProcessID(owners[i]) < hostport.ProcessID(owners[j]) })
	return owners
}
