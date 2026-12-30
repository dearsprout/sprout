package browser

import (
	"context"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	"github.com/dearsprout/sprout/internal/capabilities/browser/device"
)

const (
	windowIdleTimeout = 10 * time.Minute
	windowLifetime    = 2 * time.Hour
	maxWindows        = 4
	actionTimeout     = 12 * time.Second
)

type Manager struct {
	now        func() time.Time
	ctx        context.Context
	store      browsercontract.Store
	navigation browsercontract.NavigationAuthorizer
	snapshots  browsercontract.SnapshotStore
	launcher   browsercontract.Launcher
	devices    *device.Bridge

	admission       sync.Mutex
	mu              sync.Mutex
	clearingCookies bool
	cleanup         sync.WaitGroup
	live            map[windowKey]*window
}

type windowKey struct{ session, id string }

type window struct {
	mu                   sync.Mutex
	busy                 atomic.Bool
	terminal             atomic.Pointer[terminalIntent]
	engine               browsercontract.Engine
	disconnected         <-chan struct{}
	card                 cardPreview
	cancel               context.CancelFunc
	createdAt            time.Time
	lastAction           atomic.Pointer[time.Time]
	owner                atomic.Pointer[string]
	completed            atomic.Pointer[windowCompletion]
	approvedOrigin       string
	authorizationPending bool
	tabs                 atomic.Pointer[[]browsercontract.Tab]
	manual               atomic.Bool
	previews             map[string]manualPreview
	liveInputs           map[string]struct{}
	stream               atomic.Pointer[liveStream]
	device               atomic.Pointer[deviceWindow]
}

type manualPreview struct {
	id        string
	revision  int64
	expiresAt time.Time
	frame     browsercontract.ManualFrame
}

type Option func(*Manager)

func WithClock(now func() time.Time) Option {
	return func(m *Manager) { m.now = now }
}

func WithNavigationAuthorizer(a browsercontract.NavigationAuthorizer) Option {
	return func(m *Manager) { m.navigation = a }
}

func WithSnapshots(store browsercontract.SnapshotStore) Option {
	return func(m *Manager) { m.snapshots = store }
}

func New(ctx context.Context, store browsercontract.Store, launcher browsercontract.Launcher, options ...Option) *Manager {
	m := &Manager{now: time.Now, ctx: ctx, store: store, launcher: launcher, devices: device.New(), live: make(map[windowKey]*window)}
	for _, option := range options {
		option(m)
	}
	context.AfterFunc(ctx, m.devices.Close)
	return m
}

func (m *Manager) Wait()                        { m.cleanup.Wait() }
func (m *Manager) DeviceBridge() *device.Bridge { return m.devices }

// DeviceAvailable exposes availability without leaking the bridge implementation.
func (m *Manager) DeviceAvailable(installation string) bool { return m.devices.Available(installation) }

func (m *Manager) Available() bool {
	if live, ok := m.launcher.(interface{ Available() bool }); ok {
		return live.Available()
	}
	return m.launcher != nil
}

func (m *Manager) UnavailableError() *browsercontract.StartupError {
	return browsercontract.UnavailableError(m.launcher)
}

func (m *Manager) Recover(ctx context.Context) error {
	return m.store.InterruptBrowserRuns(ctx)
}

func (m *Manager) DirectoryAvailability() (available, canCreate bool) {
	return m.Available() || len(m.devices.Devices()) != 0, m.canCreate()
}

func (m *Manager) List(ctx context.Context, session string) (browsercontract.List, error) {
	runs, err := m.store.BrowserRuns(ctx, session)
	if err != nil {
		return browsercontract.List{}, err
	}
	available, canCreate := m.DirectoryAvailability()
	result := browsercontract.List{Available: available, CanCreate: canCreate, Runs: make([]browsercontract.Snapshot, 0, len(runs))}
	for _, run := range runs {
		result.Runs = append(result.Runs, m.snapshot(run))
	}
	return result, nil
}

func (m *Manager) Get(ctx context.Context, session, id string) (browsercontract.Snapshot, error) {
	run, err := m.store.BrowserRun(ctx, session, id)
	if err != nil {
		return browsercontract.Snapshot{}, err
	}
	return m.snapshot(run), nil
}

func (m *Manager) snapshot(run browsercontract.Run) browsercontract.Snapshot {
	switch run.Status {
	case browsercontract.Starting, browsercontract.Ready, browsercontract.WaitingForUser:
		slot := m.lookup(windowKey{run.SessionID, run.ID})
		if slot == nil {
			run.Status, run.Controller, run.Reason = browsercontract.Interrupted, browsercontract.None, "window_unavailable"
		} else if intent := slot.terminal.Load(); intent != nil && run.CreatedAt.Equal(intent.createdAt) {
			intent.apply(&run)
		} else {
			if run.Status == browsercontract.Ready && slot.busy.Load() {
				run.Status = browsercontract.Running
			}
			return slot.snapshot(run)
		}
	}
	return runSnapshot(run, false)
}

func (slot *window) snapshot(run browsercontract.Run) browsercontract.Snapshot {
	result := runSnapshot(run, slot.manual.Load())
	if tabs := slot.tabs.Load(); tabs != nil {
		result.Tabs = append([]browsercontract.Tab(nil), (*tabs)...)
		if run.Status == browsercontract.Ready && run.Controller == browsercontract.User {
			result.AllowedActions = append(result.AllowedActions, "tab_new", "tab_switch", "tab_close")
		}
	}
	if attached := slot.device.Load(); attached != nil {
		return attached.snapshot(result)
	}
	if stream := slot.stream.Load(); stream != nil && (run.Status == browsercontract.Ready || run.Status == browsercontract.Running || run.Status == browsercontract.WaitingForUser) {
		result.StreamModes = []browsercontract.StreamMode{browsercontract.StreamObserve}
		if stream.hasInput && run.Controller == browsercontract.User && run.Status == browsercontract.Ready {
			result.StreamModes = append(result.StreamModes, browsercontract.StreamControl)
			result.AllowedActions = append(result.AllowedActions, "insert_text", "key", "pointer_drag", "clipboard_copy", "clipboard_paste")
			result.FocusedInput = stream.hasFocusInput
		}
	}
	return result
}

func runSnapshot(run browsercontract.Run, manual bool) browsercontract.Snapshot {
	if run.Runtime == "device" {
		return browsercontract.Snapshot{Run: run, Provider: "ios_webview", WindowID: run.ID, Availability: "offline", AllowedActions: []string{}}
	}
	run.Runtime = "cloud"
	actions := []string{}
	if run.PreviewAvailable {
		actions = append(actions, "preview")
	}
	switch run.Status {
	case browsercontract.Ready, browsercontract.WaitingForUser:
		if !run.PreviewAvailable {
			actions = append(actions, "preview")
		}
		actions = append(actions, "close")
		if run.Controller == browsercontract.User {
			actions = append(actions, "observe", "navigate", "click", "type")
			if run.URL != "" || run.WorkID != "" {
				actions = append(actions, "return")
			}
			if manual {
				actions = append(actions, "back", "forward", "reload", "pointer_click", "scroll")
			}
		} else {
			actions = append(actions, "takeover")
		}
	case browsercontract.Running:
		if run.Controller == browsercontract.Assistant {
			actions = append(actions, "takeover")
		}
	}
	if (run.Status == browsercontract.Ready || run.Status == browsercontract.WaitingForUser || run.Status == browsercontract.Running) &&
		run.WorkID != "" && (run.WorkStatus == "queued" || run.WorkStatus == "running") {
		actions = append(actions, "stop_task")
	}
	return browsercontract.Snapshot{Run: run, Provider: "host_chromium", WindowID: run.ID, AllowedActions: actions}
}

func (m *Manager) save(ctx context.Context, run browsercontract.Run) (browsercontract.Run, error) {
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	updated, err := m.store.UpdateBrowserRun(finishCtx, run)
	if err == nil {
		if slot := m.lookup(windowKey{run.SessionID, run.ID}); slot != nil {
			if updated.WorkID != run.WorkID {
				slot.owner.Store(&updated.WorkID)
			}
			if stream := slot.stream.Load(); stream != nil {
				stream.update(updated)
			}
		}
	}
	return updated, err
}

func validURL(address string) bool {
	if len(address) > 4096 || strings.ContainsFunc(address, unicode.IsControl) {
		return false
	}
	u, err := url.Parse(address)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil
}

func setLocation(run *browsercontract.Run, page browsercontract.Page) {
	if u, err := url.Parse(page.URL); err == nil && validURL(page.URL) {
		u.RawQuery, u.Fragment, u.RawFragment, u.ForceQuery = "", "", "", false
		run.URL = u.String()
	} else {
		run.URL = ""
	}
	if run.Title == "" {
		run.Title = cleanText(page.Title, 120)
		if run.Title == "" {
			run.Title = "浏览器"
		}
	}
}

func cleanText(value string, limit int) string {
	value = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, value))
	runes := []rune(value)
	return string(runes[:min(len(runes), limit)])
}
