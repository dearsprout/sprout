package browser

import recorderr "github.com/dearsprout/sprout/internal/shared/record"

import (
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"
)

const browserExited = "browser_exited"

type terminalIntent struct {
	createdAt       time.Time
	status          browsercontract.Status
	reason          string
	snapshotPNG     []byte
	snapshotTabs    json.RawMessage
	snapshotPending bool
}

func (i *terminalIntent) apply(run *browsercontract.Run) {
	run.Status, run.Controller, run.Reason = i.status, browsercontract.None, i.reason
}

// finish owns the window lock. The database still counts this run as active
// until the engine has closed and the terminal update has committed.
func (m *Manager) finish(ctx context.Context, key windowKey, slot *window, status browsercontract.Status, reason string) (browsercontract.Run, error) {
	intent := &terminalIntent{createdAt: slot.createdAt, status: status, reason: reason}
	if m.snapshots != nil && slot.engine != nil {
		if reason != browserExited {
			captureCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), snapshotTimeout)
			intent.snapshotPNG, intent.snapshotTabs = captureWindowSnapshot(captureCtx, slot.engine)
			cancel()
		}
		if len(intent.snapshotPNG) == 0 {
			intent.snapshotPNG = slot.card.latest.Load().image()
			intent.snapshotTabs = slot.cachedTabs()
			slog.WarnContext(ctx, "browser terminal screenshot unavailable", "window_id", key.id, "cached", len(intent.snapshotPNG) != 0)
		}
		intent.snapshotPending = len(intent.snapshotPNG) != 0
	}
	slot.terminal.Store(intent)
	// A failed save cannot keep Chromium alive. Retain the bounded image in the
	// terminal intent so persistence can retry after the engine is closed.
	if err := m.saveTerminalSnapshot(context.WithoutCancel(ctx), key, slot); err != nil {
		slog.WarnContext(ctx, "browser terminal screenshot save failed", "window_id", key.id, "code", browsercontract.ErrorCode(err))
	}
	slot.closeEngine()
	return m.persistTerminal(context.WithoutCancel(ctx), key, slot)
}

func (m *Manager) persistTerminal(ctx context.Context, key windowKey, slot *window) (browsercontract.Run, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	run, err := m.store.BrowserRun(ctx, key.session, key.id)
	if errors.Is(err, recorderr.ErrNotFound) {
		m.release(key, slot)
	}
	if err != nil {
		return browsercontract.Run{}, err
	}
	intent := slot.terminal.Load()
	if intent == nil {
		return browsercontract.Run{}, recorderr.ErrConflict
	}
	if !run.CreatedAt.Equal(intent.createdAt) {
		m.release(key, slot)
		return browsercontract.Run{}, recorderr.ErrConflict
	}
	_ = m.saveTerminalSnapshot(ctx, key, slot)
	intent = slot.terminal.Load()
	active := run.Status == browsercontract.Starting || run.Status == browsercontract.Ready || run.Status == browsercontract.WaitingForUser
	if active {
		intent.apply(&run)
		// Snapshot storage may consume its entire timeout. Give the terminal
		// state its own bounded attempt so a snapshot outage cannot hide closure.
		updateCtx, finishUpdate := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		updated, err := m.store.UpdateBrowserRun(updateCtx, run)
		finishUpdate()
		if err != nil {
			return browsercontract.Run{}, err
		}
		run = updated
	}
	if intent.snapshotPending {
		return run, nil
	}
	m.release(key, slot)
	return run, nil
}

func (m *Manager) expire(key windowKey, slot *window, disconnected bool) {
	slot.mu.Lock()
	if m.lookup(key) != slot {
		slot.mu.Unlock()
		return
	}
	if slot.terminal.Load() == nil {
		status, reason := browsercontract.Closed, "window_expired"
		if m.ctx.Err() != nil {
			status, reason = browsercontract.Interrupted, "daemon_stopped"
		} else if disconnected {
			status, reason = browsercontract.Interrupted, browserExited
		}
		_, _ = m.finish(m.ctx, key, slot, status, reason)
	}
	slot.mu.Unlock()

	// Reuse the lifetime watcher for persistence retries. The slot remains
	// reserved, so a prolonged outage cannot start unbounded retries.
	delay := 50 * time.Millisecond
	for m.lookup(key) == slot && m.ctx.Err() == nil {
		timer := time.NewTimer(delay)
		select {
		case <-m.ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		slot.mu.Lock()
		if m.lookup(key) == slot {
			_, _ = m.persistTerminal(m.ctx, key, slot)
		}
		slot.mu.Unlock()
		delay = min(2*delay, 2*time.Second)
	}
}

// StopSession follows the durable close. Do not create another snapshot
// or save a terminal event on behalf of an invisible owner.
func (m *Manager) StopSession(session string) {
	m.mu.Lock()
	slots := make(map[windowKey]*window)
	for key, slot := range m.live {
		if key.session == session {
			slots[key] = slot
		}
	}
	m.mu.Unlock()
	for key, slot := range slots {
		slot.cancel()
		slot.mu.Lock()
		if m.lookup(key) == slot {
			slot.closeEngine()
			m.release(key, slot)
		}
		slot.mu.Unlock()
	}
}
