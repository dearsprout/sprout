package browser

import (
	"context"
	"errors"
	"maps"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	"github.com/dearsprout/sprout/internal/shared/network"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type windowOwnerKey struct{}

// WindowOwner resolves the current assignment at the start of each outbound
// review. The same engine can serve several successive tasks.
func WindowOwner(ctx context.Context) (session, work string) {
	if owner, ok := ctx.Value(windowOwnerKey{}).(func() (string, string)); ok {
		return owner()
	}
	return "", ""
}

func (m *Manager) canCreate() bool {
	m.mu.Lock()
	available := m.Available() && m.ctx.Err() == nil && !m.clearingCookies
	full := len(m.live) >= maxWindows
	m.mu.Unlock()
	if !available || !full {
		return available
	}
	_, slot, _ := m.oldestIdle()
	return slot != nil
}

func (m *Manager) lookup(key windowKey) *window {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.live[key]
}

func (m *Manager) oldestIdle() (windowKey, *window, time.Time) {
	m.mu.Lock()
	windows := maps.Clone(m.live)
	m.mu.Unlock()
	var oldest windowKey
	var candidate *window
	var since time.Time
	for key, slot := range windows {
		if slot.busy.Load() {
			continue
		}
		reason, idle := m.completedWindow(m.ctx, key, slot)
		if reason != "" && (candidate == nil || idle.Before(since)) {
			oldest, candidate, since = key, slot, idle
		}
	}
	return oldest, candidate, since
}

func (m *Manager) full() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.live) >= maxWindows
}

func (m *Manager) reserve(key windowKey, cancel context.CancelFunc) (*window, error) {
	// Serialize only admission. The engine and store must never run under m.mu.
	m.admission.Lock()
	defer m.admission.Unlock()
	for {
		m.mu.Lock()
		if m.ctx.Err() != nil {
			m.mu.Unlock()
			return nil, browsercontract.ErrUnavailable
		}
		if m.clearingCookies || m.live[key] != nil {
			m.mu.Unlock()
			return nil, browsercontract.ErrBusy
		}
		if len(m.live) < maxWindows {
			slot := &window{cancel: cancel}
			slot.mu.Lock()
			m.live[key] = slot
			m.cleanup.Add(1)
			m.mu.Unlock()
			return slot, nil
		}
		m.mu.Unlock()
		oldest, slot, since := m.oldestIdle()
		if slot == nil {
			if !m.full() {
				continue
			}
			return nil, browsercontract.ErrCapacity
		}
		slot.mu.Lock()
		if !m.full() {
			slot.mu.Unlock()
			continue
		}
		err := m.closeCompleted(m.ctx, oldest, slot, since)
		slot.mu.Unlock()
		if errors.Is(err, browsercontract.ErrBusy) {
			continue
		}
		if err != nil {
			return nil, err
		}
		// A pending snapshot keeps its slot until persistence succeeds.
		if m.lookup(oldest) == slot {
			return nil, browsercontract.ErrBusy
		}
	}
}

// closeEngine is called with the window lock held.
func (slot *window) closeEngine() {
	slot.authorizationPending = false
	slot.previews = nil
	slot.liveInputs = nil
	slot.stream.Store(nil)
	slot.cancel()
	if attached := slot.device.Load(); attached != nil {
		attached.revoke()
	}
	if slot.engine != nil {
		slot.engine.Close()
		slot.engine = nil
	}
}

func (m *Manager) release(key windowKey, slot *window) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.live[key] == slot {
		delete(m.live, key)
	}
}

// OpenApproved opens a separate window after a site access decision.
func (m *Manager) OpenApproved(ctx context.Context, session, work, id, title, address, origin string) (browsercontract.Result, error) {
	if address != "about:blank" && (origin == "" || network.Origin(address) != origin) {
		return browsercontract.Result{}, browsercontract.ErrBlocked
	}
	if (address != "about:blank" && !validURL(address)) || len(title) > 240 || !utf8.ValidString(title) || strings.ContainsFunc(title, unicode.IsControl) {
		return browsercontract.Result{}, browsercontract.ErrInvalid
	}
	result, _, err := m.open(ctx, browsercontract.Run{
		SessionID: session, ID: id, WorkID: work, Title: title, Runtime: "cloud", Controller: browsercontract.Assistant,
	}, address, origin)
	return result, err
}

// OpenManual starts a blank window owned by the initiating session.
func (m *Manager) OpenManual(ctx context.Context, session, id string) (browsercontract.Result, bool, error) {
	return m.open(ctx, browsercontract.Run{SessionID: session, ID: id, Title: "浏览器", Runtime: "cloud", Controller: browsercontract.User}, "", "")
}

func (m *Manager) open(ctx context.Context, request browsercontract.Run, address, origin string) (browsercontract.Result, bool, error) {
	if m.ctx.Err() != nil {
		return browsercontract.Result{}, false, browsercontract.ErrUnavailable
	}
	key := windowKey{request.SessionID, request.ID}
	existing, err := m.store.BrowserRun(ctx, key.session, key.id)
	if err == nil {
		if existing.WorkID != request.WorkID || existing.DeviceID != request.DeviceID ||
			(existing.Runtime == "device") != (request.Runtime == "device") {
			return browsercontract.Result{}, false, recorderr.ErrConflict
		}
		snapshot := m.snapshot(existing)
		if request.Controller == browsercontract.User && (snapshot.Status == browsercontract.Closed || snapshot.Status == browsercontract.Interrupted || snapshot.Status == browsercontract.Failed) {
			return browsercontract.Result{}, false, browsercontract.ErrWindowEnded
		}
		return browsercontract.Result{Run: snapshot}, false, nil
	}
	if !errors.Is(err, recorderr.ErrNotFound) {
		return browsercontract.Result{}, false, err
	}
	if request.Runtime == "device" {
		if !m.devices.Available(request.DeviceID) {
			return browsercontract.Result{}, false, browsercontract.ErrDeviceOffline
		}
	} else if !m.Available() {
		return browsercontract.Result{}, false, m.UnavailableError()
	}

	lifetime, cancel := context.WithTimeout(m.ctx, windowLifetime)
	slot, err := m.reserve(key, cancel)
	if err != nil {
		cancel()
		return browsercontract.Result{}, false, err
	}
	defer slot.mu.Unlock()
	expires, _ := lifetime.Deadline()
	request.Status, request.ExpiresAt, request.Title = browsercontract.Starting, expires.UTC(), strings.TrimSpace(request.Title)
	run, err := m.store.CreateBrowserRun(ctx, request)
	if err != nil && run.CreatedAt.IsZero() {
		slot.closeEngine()
		m.release(key, slot)
		m.cleanup.Done()
		return browsercontract.Result{}, false, err
	}
	slot.createdAt = run.CreatedAt
	// Publish the engine's disconnect channel before starting the watcher.
	// Even a failed launch needs the existing terminal persistence retries.
	defer func() { go m.watchWindow(lifetime, key, slot) }()
	if err != nil {
		// An insert can reach COMMIT even if its response is lost.
		_, finishErr := m.finish(ctx, key, slot, browsercontract.Interrupted, "window_unavailable")
		return browsercontract.Result{}, false, errors.Join(err, finishErr)
	}
	if run.Runtime == "device" {
		slot.device.Store(newDeviceWindow(m.devices, run, address))
		run.Status, run.Controller = browsercontract.Ready, browsercontract.User
		if address != "" {
			setLocation(&run, browsercontract.Page{URL: address})
		}
		updated, err := m.save(ctx, run)
		if err != nil {
			_, finishErr := m.finish(ctx, key, slot, browsercontract.Interrupted, "window_unavailable")
			return browsercontract.Result{}, false, errors.Join(err, finishErr)
		}
		return browsercontract.Result{Run: slot.snapshot(updated)}, true, nil
	}

	// Launch receives the window lifetime. Attach caller cancellation only
	// while starting so the process can remain open for a later turn.
	launchCtx, finishLaunch := context.WithTimeout(ctx, actionTimeout)
	stopLaunch := context.AfterFunc(launchCtx, cancel)
	slot.owner.Store(&run.WorkID)
	launchLifetime := context.WithValue(lifetime, windowOwnerKey{}, func() (string, string) {
		return key.session, *slot.owner.Load()
	})
	slot.engine, err = m.launcher.Launch(launchLifetime)
	stopped := stopLaunch()
	if err == nil && (!stopped || launchCtx.Err() != nil) {
		err = launchCtx.Err()
		if err == nil {
			err = context.Canceled
		}
	}
	finishLaunch()
	if err == nil {
		if lifecycle, ok := slot.engine.(browsercontract.EngineLifecycle); ok {
			slot.disconnected = lifecycle.Disconnected()
		}
		if m.snapshots != nil {
			slot.card.changed = make(chan struct{}, 1)
		}
		_, manual := slot.engine.(browsercontract.ManualEngine)
		slot.manual.Store(manual)
		if source, ok := slot.engine.(browsercontract.LiveFrameSource); ok {
			_, hasInput := slot.engine.(browsercontract.LiveInputEngine)
			_, hasFocusInput := slot.engine.(browsercontract.LiveFocusEngine)
			slot.stream.Store(&liveStream{now: m.now, lifetime: lifetime, source: source, viewport: browsercontract.DefaultViewport(), card: &slot.card, hasInput: hasInput,
				hasFocusInput: hasFocusInput, viewers: make(map[chan browsercontract.StreamFrame]struct{})})
		}
	}
	if err == nil {
		if engine, ok := slot.engine.(browsercontract.NavigationEngine); ok {
			engine.SetNavigationPolicy(func(ctx context.Context, origin string) (bool, error) {
				current := browsercontract.Run{SessionID: key.session, ID: key.id, WorkID: *slot.owner.Load()}
				return m.navigationPolicy(current)(ctx, origin)
			})
		}
	}
	var readyPage *browsercontract.Page
	var readTimeout bool
	if err == nil && request.Controller == browsercontract.Assistant {
		err = slot.setApprovedOrigin(ctx, origin)
	}
	if err == nil && request.Controller == browsercontract.Assistant && address != "about:blank" {
		slot.approvedOrigin = origin
		var page browsercontract.Page
		page, err = runNavigation(ctx, slot.engine, address)
		if err == context.DeadlineExceeded && page.Loading && validURL(page.URL) && ctx.Err() == nil {
			readTimeout = true
			err = nil
		}
		if err == nil {
			err = m.acceptPage(ctx, run, slot, page)
		}
		if err == nil {
			setLocation(&run, page)
			readyPage = &page
		}
	}
	if err == nil {
		run.Status = browsercontract.Ready
		slot.refreshTabs(ctx)
		updated, saveErr := m.save(ctx, run)
		if saveErr != nil {
			_, finishErr := m.finish(ctx, key, slot, browsercontract.Interrupted, "window_unavailable")
			return browsercontract.Result{}, false, errors.Join(saveErr, finishErr)
		}
		result := browsercontract.Result{Run: slot.snapshot(updated), Page: readyPage}
		if readyPage != nil && readyPage.Loading {
			// Main chat receives the window without the specialist's page data.
			result.Notice = "页面仍在加载，可稍后读取。"
		}
		if readyPage != nil && !readTimeout {
			attachObservationImage(ctx, slot, readyPage)
		}
		return result, true, nil
	}
	var navigation *browsercontract.NavigationApproval
	if errors.As(err, &navigation) {
		run.Status = browsercontract.Ready
		setLocation(&run, browsercontract.Page{URL: address})
		updated, saveErr := m.save(ctx, run)
		return browsercontract.Result{Run: slot.snapshot(updated)}, true, errors.Join(err, saveErr)
	}
	_, saveErr := m.finish(ctx, key, slot, browsercontract.Failed, browsercontract.ErrorCode(err))
	return browsercontract.Result{}, false, errors.Join(err, saveErr)
}

func runNavigation(ctx context.Context, engine browsercontract.Engine, address string) (browsercontract.Page, error) {
	actionCtx, cancel := context.WithTimeout(ctx, actionTimeout)
	defer cancel()
	return engine.Navigate(actionCtx, address)
}
