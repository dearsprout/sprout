package browser

import recorderr "github.com/dearsprout/sprout/internal/shared/record"

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

const snapshotTimeout = 3 * time.Second

func captureWindowSnapshot(ctx context.Context, engine browsercontract.Engine) ([]byte, json.RawMessage) {
	image, err := engine.Screenshot(ctx)
	if err != nil || !validPreviewSize(image) {
		return nil, nil
	}
	tabs := json.RawMessage(`[]`)
	if source, ok := engine.(browsercontract.TabEngine); ok {
		if current, err := source.Tabs(ctx); err == nil && current != nil {
			if data, err := json.Marshal(current); err == nil {
				tabs = data
			}
		}
	}
	return image, tabs
}

// saveTerminalSnapshot is called with the slot lock. Published intents remain
// immutable because UI projection reads them without that lock.
func (m *Manager) saveTerminalSnapshot(ctx context.Context, key windowKey, slot *window) error {
	intent := slot.terminal.Load()
	if intent == nil || !intent.snapshotPending {
		return nil
	}
	slot.card.saveMu.Lock()
	defer slot.card.saveMu.Unlock()
	saveCtx, cancel := context.WithTimeout(ctx, snapshotTimeout)
	defer cancel()
	err := m.snapshots.SaveBrowserSnapshot(saveCtx, key.session, key.id, intent.snapshotPNG, intent.snapshotTabs)
	if err == nil || errors.Is(err, recorderr.ErrInvalid) || errors.Is(err, recorderr.ErrNotFound) {
		next := *intent
		next.snapshotPNG, next.snapshotTabs = nil, nil
		next.snapshotPending = false
		slot.terminal.Store(&next)
	}
	return err
}

func workHasEnded(status string) bool {
	switch status {
	case "completed", "failed", "cancelled", "interrupted":
		return true
	}
	return false
}

type windowCompletion struct {
	work  string
	ended time.Time
}

// Poll outside the action lock so a slow database read cannot block takeover.
// A nonempty reason with a zero time means immediate closure.
func (m *Manager) completedWindow(ctx context.Context, key windowKey, slot *window) (string, time.Time) {
	if slot.terminal.Load() != nil || slot.owner.Load() == nil || m.lookup(key) != slot {
		return "", time.Time{}
	}
	readCtx, cancel := context.WithTimeout(ctx, snapshotTimeout)
	defer cancel()
	run, err := m.store.BrowserRun(readCtx, key.session, key.id)
	if err != nil || run.WorkID == "" || !workHasEnded(run.WorkStatus) || run.AwaitingInput || run.Controller == browsercontract.User || run.Status == browsercontract.WaitingForUser {
		return "", time.Time{}
	}
	reason := "work_" + run.WorkStatus
	if run.WorkStatus == "cancelled" || run.WorkStatus == "interrupted" {
		return reason, time.Time{}
	}
	completion := slot.completed.Load()
	if completion == nil || completion.work != run.WorkID {
		ended, err := m.store.BrowserChatCompletion(readCtx, key.session, run.WorkID)
		if err != nil {
			return "", time.Time{}
		}
		completion = &windowCompletion{work: run.WorkID, ended: ended}
		slot.completed.Store(completion)
	}
	since := completion.ended
	if since.IsZero() {
		return reason, since
	}
	if action := slot.lastAction.Load(); action != nil && action.After(since) {
		since = *action
	}
	if stream := slot.stream.Load(); stream != nil {
		stream.mu.Lock()
		defer stream.mu.Unlock()
		if len(stream.viewers) != 0 {
			return "", time.Time{}
		}
		if stream.lastView.After(since) {
			since = stream.lastView
		}
	}
	return reason, since
}

func (m *Manager) finishCompletedWork(ctx context.Context, key windowKey, slot *window) {
	reason, since := m.completedWindow(ctx, key, slot)
	if reason == "" || !since.IsZero() && m.now().Before(since.Add(windowIdleTimeout)) {
		return
	}
	if !slot.mu.TryLock() {
		return
	}
	defer slot.mu.Unlock()
	_ = m.closeCompleted(ctx, key, slot, since)
}

// Fence new viewers before the final capture without holding the stream lock
// across an engine call. A viewer may have joined since the idle check.
func (m *Manager) closeCompleted(ctx context.Context, key windowKey, slot *window, since time.Time) error {
	reason, idle := m.completedWindow(ctx, key, slot)
	if reason == "" || !idle.Equal(since) {
		return browsercontract.ErrBusy
	}
	if stream := slot.stream.Load(); stream != nil {
		stream.mu.Lock()
		if !since.IsZero() && (len(stream.viewers) != 0 || stream.lastView.After(since)) {
			stream.mu.Unlock()
			return browsercontract.ErrBusy
		}
		stream.closing = true
		stream.mu.Unlock()
	}
	_, err := m.finish(ctx, key, slot, browsercontract.Closed, reason)
	return err
}

func (m *Manager) watchWindow(lifetime context.Context, key windowKey, slot *window) {
	defer m.cleanup.Done()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	// Chromium shares this lifetime, so preserve a frame before cancellation
	// can tear down its process at expiry. finish still attempts a final capture.
	var preExpiry <-chan time.Time
	if deadline, ok := lifetime.Deadline(); ok {
		timer := time.NewTimer(max(0, time.Until(deadline)-snapshotTimeout))
		defer timer.Stop()
		preExpiry = timer.C
	}
	// Coalesce frames during the cooldown into a single pending signal.
	// Without a new frame there is nothing to encode or write.
	changed := slot.card.changed
	var cooldown <-chan time.Time
	for {
		select {
		case <-lifetime.Done():
			m.expire(key, slot, false)
			return
		case <-slot.disconnected:
			m.expire(key, slot, lifetime.Err() == nil)
			return
		case <-changed:
			m.saveCard(lifetime, key, slot)
			changed = nil
			cooldown = time.After(cardSaveInterval)
		case <-cooldown:
			cooldown = nil
			changed = slot.card.changed
		case <-ticker.C:
			m.finishCompletedWork(lifetime, key, slot)
		case <-preExpiry:
			preExpiry = nil
			if m.snapshots != nil && slot.mu.TryLock() {
				if m.lookup(key) == slot && slot.terminal.Load() == nil && slot.engine != nil {
					ctx, cancel := context.WithTimeout(lifetime, snapshotTimeout)
					if image, _ := captureWindowSnapshot(ctx, slot.engine); len(image) != 0 {
						slot.card.remember(&cardImage{png: image})
					}
					cancel()
				}
				slot.mu.Unlock()
			}
		}
	}
}
