package http

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	device "github.com/dearsprout/sprout/internal/features/browser/api/device"
	"golang.org/x/sync/errgroup"
)

const (
	browserDeviceProtocol    = "sprout.browser-device.v1"
	browserDeviceReadLimit   = 64 << 10
	browserDeviceOperation   = 4 * time.Second
	browserDevicePingPeriod  = 15 * time.Second
	browserDevicePongTimeout = 8 * time.Second
)

var errBrowserDeviceMessage = errors.New("invalid device browser message")

type browserDeviceInstallations interface {
	VerifyIOSInstallation(context.Context, string, [32]byte) error
}

type deviceControl interface {
	GrantDeviceControl(context.Context, *device.Connection, device.Scope, string) (device.Lease, error)
	RevokeDeviceControl(context.Context, *device.Connection, string) error
}

func (a *browserRoutes) registerBrowserDevices(mux *http.ServeMux) {
	bridge := a.browser.DeviceBridge()
	mux.HandleFunc("GET /api/v1/sessions/{id}/browser-devices", func(w http.ResponseWriter, r *http.Request) {
		session := r.PathValue("id")
		if !validID(w, session) {
			return
		}
		if _, err := a.browser.List(r.Context(), session); err != nil {
			a.fail(w, r, err)
			return
		}
		list := make([]device.Device, 0)
		if bridge != nil {
			list = bridge.Devices()
		}
		writeJSON(w, http.StatusOK, struct {
			Devices []device.Device `json:"devices"`
		}{Devices: list})
	})
	store, _ := a.store.(browserDeviceInstallations)
	pending := make(chan struct{}, 16)
	mux.HandleFunc("GET /api/v1/ios/installations/{installation}/browser-bridge", func(w http.ResponseWriter, r *http.Request) {
		socket := a.acceptBrowserDevice(w, r, store, bridge, pending)
		if socket == nil {
			return
		}
		defer socket.ws.CloseNow()
		socket.serve(r.Context(), a.browser)
	})
}

func (a *browserRoutes) acceptBrowserDevice(w http.ResponseWriter, r *http.Request, store browserDeviceInstallations, bridge *device.Bridge, pending chan struct{}) *browserDeviceSocket {
	if r.Method != http.MethodGet || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		writeError(w, http.StatusUpgradeRequired, "expected a WebSocket upgrade")
		return nil
	}
	protocols := r.Header.Values("Sec-WebSocket-Protocol")
	if len(protocols) != 1 || strings.TrimSpace(protocols[0]) != browserDeviceProtocol {
		writeError(w, http.StatusBadRequest, "invalid browser device subprotocol")
		return nil
	}
	if len(r.Header.Values("Origin")) != 0 || len(r.Header.Values("Sec-Fetch-Site")) != 0 {
		writeError(w, http.StatusForbidden, "device browser routes require a native client")
		return nil
	}
	id := r.PathValue("installation")
	if headers := r.Header.Values(installationIDHeader); len(headers) != 0 && (len(headers) != 1 || !strings.EqualFold(headers[0], id)) {
		writeError(w, http.StatusUnauthorized, "invalid iOS installation")
		return nil
	}
	digest, ok := installationDigest(w, r, id)
	if !ok {
		return nil
	}
	if bridge == nil || store == nil {
		writeError(w, http.StatusServiceUnavailable, "device browser is unavailable")
		return nil
	}
	select {
	case pending <- struct{}{}:
		defer func() { <-pending }()
	default:
		writeError(w, http.StatusServiceUnavailable, "too many browser device handshakes")
		return nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), browserDeviceOperation)
	err := store.VerifyIOSInstallation(ctx, id, digest)
	cancel()
	if err != nil {
		a.failInstallation(w, r, err)
		return nil
	}
	id = strings.ToLower(id)
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{browserDeviceProtocol}})
	if err != nil {
		return nil
	}
	socket, err := readBrowserDeviceHello(r.Context(), ws, bridge, id)
	if err != nil {
		if errors.Is(err, errBrowserDeviceMessage) || errors.Is(err, device.ErrInvalid) || errors.Is(err, device.ErrCapacity) {
			_ = writeBrowserDeviceError(r.Context(), ws, err)
		}
		_ = ws.CloseNow()
		return nil
	}
	return socket
}

type browserDeviceSocket struct {
	ws     *websocket.Conn
	conn   *device.Connection
	bridge *device.Bridge
	send   sync.Mutex
	// Only the read loop changes this binding. Shutdown uses it after Wait.
	leaseID string
}

func readBrowserDeviceHello(ctx context.Context, ws *websocket.Conn, bridge *device.Bridge, id string) (*browserDeviceSocket, error) {
	ws.SetReadLimit(browserDeviceReadLimit)
	readCtx, cancel := context.WithTimeout(ctx, browserDeviceOperation)
	frame, err := readBrowserDeviceFrame(readCtx, ws)
	cancel()
	if err != nil {
		return nil, err
	}
	var hello struct {
		Type    string        `json:"type"`
		Actions []device.Kind `json:"actions"`
	}
	if frame.kind != "hello" || !frame.decode(&hello, "type", "actions") {
		return nil, errBrowserDeviceMessage
	}
	conn, err := bridge.Prepare(id, hello.Actions)
	if err != nil {
		return nil, err
	}
	if err := writeBrowserStreamJSON(ctx, ws, struct {
		Type     string `json:"type"`
		DeviceID string `json:"deviceId"`
	}{"ready", id}); err != nil {
		conn.Close()
		return nil, err
	}
	if err := conn.Publish(); err != nil {
		conn.Close()
		return nil, err
	}
	return &browserDeviceSocket{ws: ws, conn: conn, bridge: bridge}, nil
}

func (s *browserDeviceSocket) serve(ctx context.Context, control deviceControl) {
	group, live := errgroup.WithContext(ctx)
	group.Go(func() error { return s.readFrames(live, control) })
	group.Go(func() error { return s.writeCommands(live) })
	group.Go(func() error { return s.keepAlive(live) })
	group.Go(func() error {
		select {
		case <-s.conn.Done():
			return device.ErrUnavailable
		case <-live.Done():
			return live.Err()
		}
	})
	_ = group.Wait()
	s.conn.Close()
	// Release the socket before attempting a limited storage cleanup.
	_ = s.ws.CloseNow()
	if s.leaseID != "" {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), browserDeviceOperation)
		defer cancel()
		_ = control.RevokeDeviceControl(cleanup, s.conn, s.leaseID)
	}
}

func (s *browserDeviceSocket) keepAlive(ctx context.Context) error {
	ticker := time.NewTicker(browserDevicePingPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			wait, cancel := context.WithTimeout(ctx, browserDevicePongTimeout)
			err := s.ws.Ping(wait)
			cancel()
			if err != nil {
				return err
			}
		}
	}
}

func (s *browserDeviceSocket) writeCommands(ctx context.Context) error {
	for {
		command, err := s.conn.Next(ctx)
		if err != nil {
			return err
		}
		s.send.Lock()
		// A grant holds send until its lease frame is written. A revoke may
		// have retired a command while this writer was waiting for that lock.
		if s.bridge.ActiveLease(s.conn.InstallationID(), command.LeaseID, command.Scope) && time.Now().Before(command.Deadline) {
			writeCtx, cancel := context.WithDeadline(ctx, command.Deadline)
			err = writeBrowserStreamJSON(writeCtx, s.ws, struct {
				Type string `json:"type"`
				device.Command
			}{"op", command})
			cancel()
		}
		s.send.Unlock()
		if err != nil {
			return err
		}
	}
}

func (s *browserDeviceSocket) readFrames(ctx context.Context, control deviceControl) error {
	for {
		frame, err := readBrowserDeviceFrame(ctx, s.ws)
		if err != nil {
			if errors.Is(err, errBrowserDeviceMessage) {
				_ = s.writeError(ctx, err)
			}
			return err
		}
		switch frame.kind {
		case "grant":
			if err := s.grant(ctx, control, frame); err != nil {
				return err
			}
		case "revoke":
			if err := s.revoke(ctx, control, frame); err != nil {
				return err
			}
		case "ack":
			var input struct {
				Type string `json:"type"`
				device.Ack
			}
			if !frame.decode(&input, "type", "actionId", "sessionId", "runId", "windowId", "leaseId", "revision", "status", "snapshot") {
				_ = s.writeError(ctx, errBrowserDeviceMessage)
				return errBrowserDeviceMessage
			}
			if err := s.conn.Ack(input.Ack); err != nil {
				if err := s.writeError(ctx, err); err != nil {
					return err
				}
			}
		default:
			_ = s.writeError(ctx, errBrowserDeviceMessage)
			return errBrowserDeviceMessage
		}
	}
}

func (s *browserDeviceSocket) grant(ctx context.Context, control deviceControl, frame browserDeviceFrame) error {
	var input struct {
		Type string `json:"type"`
		device.Scope
		Origin string `json:"origin"`
	}
	if !frame.decodeLease(&input, "type", "sessionId", "runId", "windowId", "origin") ||
		!isID(input.SessionID) || !isID(input.RunID) || !isID(input.WindowID) || len(input.Origin) > 2048 {
		_ = s.writeError(ctx, errBrowserDeviceMessage)
		return errBrowserDeviceMessage
	}
	s.send.Lock()
	defer s.send.Unlock()
	action, cancel := context.WithTimeout(ctx, browserDeviceOperation)
	lease, err := control.GrantDeviceControl(action, s.conn, input.Scope, input.Origin)
	cancel()
	if err != nil {
		return writeBrowserDeviceError(ctx, s.ws, err)
	}
	s.leaseID = lease.ID
	return writeBrowserStreamJSON(ctx, s.ws, struct {
		Type string `json:"type"`
		device.Lease
	}{"lease", lease})
}

func (s *browserDeviceSocket) revoke(ctx context.Context, control deviceControl, frame browserDeviceFrame) error {
	var input struct {
		Type    string `json:"type"`
		LeaseID string `json:"leaseId"`
	}
	if !frame.decodeLease(&input, "type", "leaseId") || !isID(input.LeaseID) {
		_ = s.writeError(ctx, errBrowserDeviceMessage)
		return errBrowserDeviceMessage
	}
	s.send.Lock()
	defer s.send.Unlock()
	action, cancel := context.WithTimeout(ctx, browserDeviceOperation)
	err := control.RevokeDeviceControl(action, s.conn, input.LeaseID)
	cancel()
	if err != nil {
		return writeBrowserDeviceError(ctx, s.ws, err)
	}
	if s.leaseID == input.LeaseID {
		s.leaseID = ""
	}
	return writeBrowserStreamJSON(ctx, s.ws, struct {
		Type    string `json:"type"`
		LeaseID string `json:"leaseId"`
	}{"revoked", input.LeaseID})
}
