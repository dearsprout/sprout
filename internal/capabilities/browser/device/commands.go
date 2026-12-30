package device

import (
	"context"
	"slices"
	"time"
)

// Execute enqueues at most one action on the current lease. Its ActionID is
// bound to the initial request and lease. Retry the same tuple to read an
// accepted action's outcome. Supplying it on a new lease cannot replay it.
func (b *Bridge) Execute(ctx context.Context, installationID, leaseID string, scope Scope, request Request) (Result, error) {
	if !request.valid() {
		return Result{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	command, first, wait, err := b.enqueue(ctx, installationID, leaseID, scope, request)
	if err != nil {
		return Result{}, err
	}
	if !first {
		select {
		case <-command.done:
			return copyResult(command.result), command.err
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-command.done:
	case <-ctx.Done():
		b.abandon(command, ctx.Err())
	case <-timer.C:
		b.abandon(command, context.DeadlineExceeded)
	}
	return copyResult(command.result), command.err
}

func (b *Bridge) enqueue(ctx context.Context, installationID, leaseID string, scope Scope, request Request) (*commandState, bool, time.Duration, error) {
	digest := b.digest(request)
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, false, 0, err
	}
	if b.closed {
		return nil, false, 0, ErrUnavailable
	}
	now := time.Now()
	b.pruneLocked(now)
	lease := b.scopedLeaseLocked(installationID, leaseID, scope)
	if lease == nil {
		return nil, false, 0, ErrLease
	}
	key := actionKey{session: scope.SessionID, run: scope.RunID, id: request.ActionID}
	if prior := b.actions[key]; prior != nil {
		if prior.lease != lease || prior.digest != digest {
			return nil, false, 0, ErrConflict
		}
		return prior, false, 0, nil
	}
	if lease.connection.lease != lease {
		return nil, false, 0, ErrLease
	}
	if !lease.connection.capabilities[request.Kind] {
		return nil, false, 0, ErrUnsupported
	}
	if lease.pending != nil {
		return nil, false, 0, ErrBusy
	}
	if len(lease.actionKeys) >= maxActions {
		return nil, false, 0, ErrCapacity
	}
	switch request.Kind {
	case Navigate:
		_, origin := urlOrigin(request.Args.URL)
		if origin != lease.value.Origin {
			return nil, false, 0, ErrBlocked
		}
	case Click, Type:
		role := lease.references[request.Args.Ref]
		if role == "" || request.Kind == Type && role != "textbox" {
			return nil, false, 0, ErrStale
		}
	}
	deadline := now.Add(CommandLifetime)
	if lease.expiresAt.Before(deadline) {
		deadline = lease.expiresAt
	}
	if requestDeadline, ok := ctx.Deadline(); ok && requestDeadline.Before(deadline) {
		deadline = requestDeadline
	}
	if !now.Before(deadline) {
		return nil, false, 0, context.DeadlineExceeded
	}
	command := &commandState{
		lease: lease, deadline: deadline, digest: digest, done: make(chan struct{}),
		command: Command{Request: request, LeaseID: leaseID, Scope: scope, Deadline: deadline.UTC()},
	}
	lease.actionKeys = append(lease.actionKeys, key)
	b.actions[key] = command
	lease.pending = command
	lease.connection.signalLocked()
	return command, true, deadline.Sub(now), nil
}

func (b *Bridge) abandon(command *commandState, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if command.finished {
		return
	}
	if command.dispatched {
		b.closeConnectionLocked(command.lease.connection)
		return
	}
	b.finishLocked(command, Result{Status: Rejected}, err)
}

// Next transfers a command to the transport once. Its return is the dispatch
// boundary. A missing outcome after this point is treated as uncertain, even
// when the transport may have failed before writing the command.
func (c *Connection) Next(ctx context.Context) (Command, error) {
	for {
		command, changed, err := c.next(ctx)
		if err != nil || changed == nil {
			return command, err
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return Command{}, ctx.Err()
		}
	}
}

func (c *Connection) next(ctx context.Context) (Command, <-chan struct{}, error) {
	b := c.bridge
	b.mu.Lock()
	defer b.mu.Unlock()
	if c.closed || !c.ready {
		return Command{}, nil, ErrUnavailable
	}
	if err := ctx.Err(); err != nil {
		return Command{}, nil, err
	}
	now := time.Now()
	b.pruneLocked(now)
	lease := c.lease
	if lease == nil || lease.pending == nil || lease.pending.dispatched {
		return Command{}, c.changed, nil
	}
	command := lease.pending
	if !now.Before(command.deadline) {
		b.finishLocked(command, Result{Status: Rejected}, context.DeadlineExceeded)
		return Command{}, c.changed, nil
	}
	command.dispatched = true
	lease.revision++
	command.command.Revision = lease.revision
	lease.references = nil
	envelope := command.command
	command.command.Args = Arguments{}
	return envelope, nil, nil
}

// Ack accepts only the current connection's matching command. Exact repeats of
// accepted acknowledgements have no effect. Rejected promises no local dispatch;
// clients use OutcomeUnknown whenever they cannot make that promise.
func (c *Connection) Ack(ack Ack) error {
	switch ack.Status {
	case Applied:
	case Rejected, OutcomeUnknown:
		if ack.Snapshot != nil {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	b := c.bridge
	b.mu.Lock()
	defer b.mu.Unlock()
	if c.closed {
		return ErrUnavailable
	}
	now := time.Now()
	b.pruneLocked(now)
	lease := b.leases[ack.LeaseID]
	if lease == nil || lease.connection != c || lease.value.Scope != ack.Scope {
		return ErrLease
	}
	key := actionKey{session: ack.SessionID, run: ack.RunID, id: ack.ActionID}
	command := b.actions[key]
	if command == nil || command.lease != lease || command.command.Revision != ack.Revision || !command.dispatched {
		return ErrConflict
	}
	snapshot, err := checkedSnapshot(ack.Snapshot, lease.value.Origin)
	if err != nil {
		// A reply from a different origin invalidates the current grant.
		// Only an observation is known to have no external effect.
		if err == ErrBlocked && lease.pending == command {
			if command.command.Kind == Observe {
				b.finishLocked(command, Result{Status: Rejected}, ErrLease)
			}
			b.retireLocked(lease, ErrLease)
		}
		return err
	}
	if ack.Status == Applied && command.command.Kind == Observe && snapshot == nil {
		return ErrInvalid
	}
	if command.finished {
		if command.acknowledged && command.result.Status == ack.Status && equalSnapshot(command.result.Snapshot, snapshot) {
			return nil
		}
		return ErrConflict
	}
	if !now.Before(command.deadline) {
		b.closeConnectionLocked(c)
		return ErrConflict
	}
	command.acknowledged = true
	switch ack.Status {
	case Applied:
		if snapshot != nil {
			lease.references = make(map[string]string, len(snapshot.Elements))
			for _, element := range snapshot.Elements {
				lease.references[element.Ref] = element.Role
			}
		}
		b.finishLocked(command, Result{Status: Applied, Snapshot: snapshot}, nil)
	case Rejected:
		b.finishLocked(command, Result{Status: Rejected}, ErrRejected)
	case OutcomeUnknown:
		b.closeConnectionLocked(c)
	}
	return nil
}

func equalSnapshot(a, b *Snapshot) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.URL == b.URL && a.Title == b.Title && a.Text == b.Text &&
		a.Truncated == b.Truncated && slices.Equal(a.Elements, b.Elements)
}
