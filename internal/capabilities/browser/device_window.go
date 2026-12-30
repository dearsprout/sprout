package browser

import recorderr "github.com/dearsprout/sprout/internal/shared/record"

import (
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

import (
	"context"
	"errors"
	"github.com/dearsprout/sprout/internal/capabilities/browser/device"
	"github.com/dearsprout/sprout/internal/shared/network"
	"sync/atomic"
	"time"
)

type deviceWindow struct {
	bridge       *device.Bridge
	scope        device.Scope
	installation string
	opening      string
	control      atomic.Pointer[deviceControl]
}

type deviceControl struct {
	conn  *device.Connection
	lease device.Lease
}

func newDeviceWindow(bridge *device.Bridge, run browsercontract.Run, opening string) *deviceWindow {
	return &deviceWindow{
		bridge: bridge, installation: run.DeviceID, opening: opening,
		scope: device.Scope{SessionID: run.SessionID, RunID: run.ID, WindowID: run.ID},
	}
}

func (w *deviceWindow) snapshot(run browsercontract.Snapshot) browsercontract.Snapshot {
	switch run.Status {
	case browsercontract.Ready, browsercontract.Running, browsercontract.WaitingForUser:
	default:
		return run
	}
	run.OpeningURL = w.opening
	run.AllowedActions = []string{"close"}
	if run.WorkID != "" && (run.WorkStatus == "queued" || run.WorkStatus == "running") {
		run.AllowedActions = append(run.AllowedActions, "stop_task")
	}
	run.Availability, run.DeviceLease, run.Controller = "offline", "awaiting_user", browsercontract.None
	control := w.control.Load()
	if control != nil {
		run.DeviceLease = "expired"
	}
	if w.bridge.Available(w.installation) {
		run.Availability, run.Controller = "online", browsercontract.User
		if control != nil && w.bridge.ActiveLease(w.installation, control.lease.ID, w.scope) {
			run.Controller, run.DeviceLease = browsercontract.Assistant, "active"
			run.LeaseExpiresAt = &control.lease.ExpiresAt
		}
	}
	return run
}

func (m *Manager) OpenDevice(ctx context.Context, session, id, installation string) (browsercontract.Result, bool, error) {
	if installation == "" {
		return browsercontract.Result{}, false, browsercontract.ErrInvalid
	}
	return m.open(ctx, browsercontract.Run{
		SessionID: session, ID: id, Title: "应用内浏览器", Runtime: "device", DeviceID: installation, Controller: browsercontract.User,
	}, "", "")
}

func (m *Manager) GrantDeviceControl(ctx context.Context, conn *device.Connection, scope device.Scope, origin string) (device.Lease, error) {
	run, slot, err := m.lockWindow(ctx, scope.SessionID, scope.RunID)
	if err != nil {
		return device.Lease{}, err
	}
	defer slot.mu.Unlock()
	w := slot.device.Load()
	if w == nil || w.scope != scope || w.installation != conn.InstallationID() {
		return device.Lease{}, recorderr.ErrNotFound
	}
	lease, err := conn.GrantUntil(scope, origin, run.ExpiresAt)
	if err != nil {
		return device.Lease{}, err
	}
	if prior := w.control.Load(); prior != nil && prior.lease.ID == lease.ID && prior.conn == conn {
		return lease, nil
	}
	// The device has approved this origin. Store no native URL or user input.
	run.Controller, run.Status, run.Reason, run.URL = browsercontract.Assistant, browsercontract.Ready, "", lease.Origin
	if _, err := m.save(ctx, run); err != nil {
		_ = conn.Revoke(lease.ID)
		return device.Lease{}, err
	}
	w.control.Store(&deviceControl{conn: conn, lease: lease})
	return lease, nil
}

// OpenDeviceForWork requests a window on the authenticated installation. The
// assistant cannot send input until the user opens it and grants control there.
func (m *Manager) OpenDeviceForWork(ctx context.Context, session, work, id, installation, title, address, origin string) (browsercontract.Result, error) {
	if work == "" || !m.devices.Available(installation) {
		return browsercontract.Result{}, browsercontract.ErrDeviceOffline
	}
	if !validURL(address) || origin == "" || network.Origin(address) != origin || len(title) > 240 {
		return browsercontract.Result{}, browsercontract.ErrBlocked
	}
	result, _, err := m.open(ctx, browsercontract.Run{
		SessionID: session, ID: id, WorkID: work, Title: cleanText(title, 120), Runtime: "device", DeviceID: installation,
		Controller: browsercontract.Assistant,
	}, address, origin)
	return result, err
}

func (m *Manager) RevokeDeviceControl(ctx context.Context, conn *device.Connection, leaseID string) error {
	lease, ok := conn.Lease(leaseID)
	if !ok {
		return device.ErrLease
	}
	// Revoke immediately to fence any operation queued before the request.
	if err := conn.Revoke(leaseID); err != nil && !errors.Is(err, device.ErrUnavailable) {
		return err
	}
	slot := m.lookup(windowKey{lease.SessionID, lease.RunID})
	if slot == nil {
		return nil
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	w := slot.device.Load()
	if w == nil {
		return nil
	}
	control := w.control.Load()
	if control == nil || control.conn != conn || control.lease.ID != leaseID || slot.terminal.Load() != nil {
		return nil
	}
	run, err := m.store.BrowserRun(ctx, lease.SessionID, lease.RunID)
	if err != nil {
		return err
	}
	run.Status, run.Controller, run.Reason = browsercontract.Ready, browsercontract.User, ""
	_, err = m.save(ctx, run)
	if err == nil {
		w.control.Store(nil)
	}
	return err
}

func (w *deviceWindow) revoke() {
	if control := w.control.Load(); control != nil {
		_ = w.bridge.Revoke(w.installation, control.lease.ID, w.scope)
	}
}

func (m *Manager) deviceAction(ctx context.Context, run browsercontract.Run, slot *window, w *deviceWindow, operator browsercontract.Controller, action browsercontract.Action) (browsercontract.Result, error) {
	if action.Kind == "close" {
		if operator == browsercontract.Assistant && w.snapshot(runSnapshot(run, false)).Controller != browsercontract.Assistant {
			return browsercontract.Result{}, browsercontract.ErrControl
		}
		updated, err := m.finish(ctx, windowKey{run.SessionID, run.ID}, slot, browsercontract.Closed, "")
		if err != nil {
			return browsercontract.Result{}, err
		}
		return browsercontract.Result{Run: slot.snapshot(updated)}, nil
	}
	if operator != browsercontract.Assistant {
		return browsercontract.Result{}, browsercontract.ErrControl
	}
	control := w.control.Load()
	if control == nil || !w.bridge.ActiveLease(w.installation, control.lease.ID, w.scope) ||
		run.Controller != browsercontract.Assistant || run.Status != browsercontract.Ready {
		return browsercontract.Result{}, browsercontract.ErrControl
	}
	if action.ApprovedOrigin == "" || action.ApprovedOrigin != control.lease.Origin {
		return browsercontract.Result{}, browsercontract.ErrBlocked
	}
	if action.DispatchID == "" {
		return browsercontract.Result{}, browsercontract.ErrInvalid
	}
	callCtx, cancel := context.WithTimeout(ctx, min(actionTimeout, time.Until(run.ExpiresAt)))
	defer cancel()
	slot.busy.Store(true)
	defer slot.busy.Store(false)
	result, err := w.bridge.Execute(callCtx, w.installation, control.lease.ID, w.scope, device.Request{
		ActionID: action.DispatchID, Kind: device.Kind(action.Kind),
		Args: device.Arguments{URL: action.URL, Ref: action.Ref, Text: action.Text},
	})
	if err != nil {
		return browsercontract.Result{}, deviceActionError(err)
	}
	var page *browsercontract.Page
	if data := result.Snapshot; data != nil {
		page = &browsercontract.Page{URL: data.URL, Title: data.Title, Text: data.Text, Truncated: data.Truncated}
		for _, element := range data.Elements {
			page.Elements = append(page.Elements, browsercontract.Element{Ref: element.Ref, Role: element.Role, Name: element.Name})
		}
		setLocation(&run, *page)
	}
	// Dispatch consumes the previous references even if the URL is
	// unchanged or an input succeeds without a snapshot.
	run, err = m.save(ctx, run)
	if err != nil {
		return browsercontract.Result{}, afterActionDispatch(action, err)
	}
	snapshot := slot.snapshot(run)
	if snapshot.Controller != browsercontract.Assistant {
		page = nil
		if action.Kind == "observe" {
			return browsercontract.Result{}, browsercontract.ErrControl
		}
	}
	return browsercontract.Result{Run: snapshot, Page: page}, nil
}

func deviceActionError(err error) error {
	switch {
	case errors.Is(err, device.ErrOutcomeUnknown):
		return browsercontract.ErrOutcomeUnknown
	case errors.Is(err, device.ErrLease):
		return browsercontract.ErrControl
	case errors.Is(err, device.ErrUnavailable):
		return browsercontract.ErrDeviceOffline
	case errors.Is(err, device.ErrStale):
		return browsercontract.ErrStale
	case errors.Is(err, device.ErrBusy):
		return browsercontract.ErrBusy
	case errors.Is(err, device.ErrBlocked), errors.Is(err, device.ErrRejected):
		return browsercontract.ErrBlocked
	case errors.Is(err, device.ErrUnsupported), errors.Is(err, device.ErrInvalid):
		return browsercontract.ErrInvalid
	default:
		return err
	}
}
