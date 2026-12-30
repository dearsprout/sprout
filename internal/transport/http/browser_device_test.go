package http

import (
	alarmsdata "github.com/dearsprout/sprout/internal/features/alarms/contract"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"

	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"github.com/coder/websocket"
	"github.com/dearsprout/sprout/internal/capabilities/browser"
	"github.com/dearsprout/sprout/internal/capabilities/browser/device"

	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const deviceTestID = "5df08a98-4e57-4b68-a7f7-58b57eab0b12"

var deviceTestToken = bytes.Repeat([]byte{0x37}, 32)

type testBrowserDeviceAuth struct{ Store }

func (testBrowserDeviceAuth) VerifyIOSInstallation(_ context.Context, id string, digest [32]byte) error {
	if id != deviceTestID || digest != sha256.Sum256(deviceTestToken) {
		return alarmsdata.ErrInstallation
	}
	return nil
}

type testBrowserDeviceControl struct {
	admitted chan device.Lease
	release  chan struct{}
	revoked  chan string
}

func (s testBrowserDeviceControl) GrantDeviceControl(ctx context.Context, c *device.Connection, scope device.Scope, origin string) (device.Lease, error) {
	lease, err := c.Grant(scope, origin)
	if err != nil {
		return device.Lease{}, err
	}
	select {
	case s.admitted <- lease:
	case <-ctx.Done():
		return device.Lease{}, ctx.Err()
	}
	select {
	case <-s.release:
		return lease, nil
	case <-ctx.Done():
		return device.Lease{}, ctx.Err()
	}
}

func (s testBrowserDeviceControl) RevokeDeviceControl(_ context.Context, c *device.Connection, id string) error {
	if _, ok := c.Lease(id); ok {
		select {
		case s.revoked <- id:
		default:
		}
	}
	return c.Revoke(id)
}

func serveBrowserDeviceTest(t *testing.T, bridge *device.Bridge, control deviceControl) string {
	t.Helper()
	a := &browserRoutes{httpCore: &httpCore{}}
	mux := http.NewServeMux()
	pending := make(chan struct{}, 2)
	mux.HandleFunc("GET /api/v1/ios/installations/{installation}/browser-bridge", func(w http.ResponseWriter, r *http.Request) {
		socket := a.acceptBrowserDevice(w, r, testBrowserDeviceAuth{}, bridge, pending)
		if socket != nil {
			socket.serve(r.Context(), control)
		}
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return strings.Replace(ts.URL, "http://", "ws://", 1) + "/api/v1/ios/installations/"
}

func dialBrowserDevice(ctx context.Context, url, id string, headers http.Header) (*websocket.Conn, *http.Response, error) {
	return websocket.Dial(ctx, url+id+"/browser-bridge", &websocket.DialOptions{
		HTTPHeader: headers, Subprotocols: []string{browserDeviceProtocol},
	})
}

func deviceTestHeaders() http.Header {
	return http.Header{installationTokenHeader: {base64.RawURLEncoding.EncodeToString(deviceTestToken)}}
}

func receiveBrowserDeviceTest(t *testing.T, ws *websocket.Conn) map[string]json.RawMessage {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	_, payload, err := ws.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		t.Fatal(err)
	}
	return fields
}

func sendBrowserDeviceTest(t *testing.T, ws *websocket.Conn, value any) {
	t.Helper()
	if err := writeBrowserStreamJSON(t.Context(), ws, value); err != nil {
		t.Fatal(err)
	}
}

func requireDeviceMessage(t *testing.T, fields map[string]json.RawMessage, kind string) {
	t.Helper()
	if got := string(fields["type"]); got != `"`+kind+`"` {
		t.Fatalf("message type = %s, want %s", got, kind)
	}
}

func TestBrowserDeviceAuthenticationRejectsBrowserAndForeignInstallation(t *testing.T) {
	bridge := device.New()
	defer bridge.Close()
	url := serveBrowserDeviceTest(t, bridge, testBrowserDeviceControl{})
	origin, _, _ := strings.Cut(strings.TrimPrefix(url, "ws://"), "/")
	for _, tc := range []struct {
		name, id string
		header   string
		value    string
		status   int
	}{
		{name: "cross origin", id: deviceTestID, header: "Origin", value: "https://unrelated.example", status: http.StatusForbidden},
		{name: "same origin browser", id: deviceTestID, header: "Origin", value: "http://" + origin, status: http.StatusForbidden},
		{name: "fetch metadata", id: deviceTestID, header: "Sec-Fetch-Site", value: "same-origin", status: http.StatusForbidden},
		{name: "wrong installation", id: "16682305-6524-4717-8080-8b94d4a0bfb3", status: http.StatusUnauthorized},
		{name: "conflicting installation header", id: deviceTestID, header: installationIDHeader, value: "16682305-6524-4717-8080-8b94d4a0bfb3", status: http.StatusUnauthorized},
		{name: "wrong token", id: deviceTestID, header: installationTokenHeader, value: base64.RawURLEncoding.EncodeToString(make([]byte, 32)), status: http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			headers := deviceTestHeaders()
			if tc.header != "" {
				headers.Set(tc.header, tc.value)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			ws, response, err := dialBrowserDevice(ctx, url, tc.id, headers)
			if ws != nil {
				_ = ws.CloseNow()
			}
			if err == nil || ws != nil || response == nil || response.StatusCode != tc.status {
				t.Fatalf("unauthorized upgrade = %v, %v, %v", ws, response, err)
			}
		})
	}
	if devices := bridge.Devices(); len(devices) != 0 {
		t.Fatalf("rejected registrations visible = %v", devices)
	}
}

func TestBrowserDeviceSendsLeaseBeforeQueuedCommand(t *testing.T) {
	bridge := device.New()
	defer bridge.Close()
	control := testBrowserDeviceControl{make(chan device.Lease, 1), make(chan struct{}), make(chan string, 1)}
	url := serveBrowserDeviceTest(t, bridge, control)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	ws, _, err := dialBrowserDevice(ctx, url, deviceTestID, deviceTestHeaders())
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	sendBrowserDeviceTest(t, ws, map[string]any{"type": "hello", "actions": []string{"observe"}, "future": true})
	ready := receiveBrowserDeviceTest(t, ws)
	requireDeviceMessage(t, ready, "ready")
	if string(ready["deviceId"]) != `"`+deviceTestID+`"` {
		t.Fatalf("ready device ID = %s", ready["deviceId"])
	}
	sendBrowserDeviceTest(t, ws, map[string]string{
		"type": "grant", "sessionId": "session", "runId": "run", "windowId": "window", "origin": "https://example.test",
	})
	var lease device.Lease
	select {
	case lease = <-control.admitted:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	outcome := make(chan error, 1)
	go func() {
		result, err := bridge.Execute(ctx, deviceTestID, lease.ID, lease.Scope, device.Request{ActionID: "action", Kind: device.Observe})
		if err == nil && result.Status != device.Applied {
			err = recorderr.ErrInvalid
		}
		outcome <- err
	}()
	arrived := make(chan []byte, 1)
	go func() {
		_, body, _ := ws.Read(ctx)
		arrived <- body
	}()
	// Simulate a durable grant that wakes a model worker before the read loop
	// finishes writing the lease. Its operation must not reach the client yet.
	select {
	case early := <-arrived:
		t.Fatalf("frame before grant write = %s", early)
	case <-time.After(40 * time.Millisecond):
	}
	close(control.release)
	var payload []byte
	select {
	case payload = <-arrived:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var leaseFrame map[string]json.RawMessage
	if err := json.Unmarshal(payload, &leaseFrame); err != nil {
		t.Fatal(err)
	}
	requireDeviceMessage(t, leaseFrame, "lease")
	if string(leaseFrame["id"]) != `"`+lease.ID+`"` {
		t.Fatalf("lease frame ID = %s", leaseFrame["id"])
	}
	command := receiveBrowserDeviceTest(t, ws)
	requireDeviceMessage(t, command, "op")
	if string(command["leaseId"]) != `"`+lease.ID+`"` || string(command["actionId"]) != `"action"` || string(command["revision"]) != "1" {
		t.Fatalf("operation identity = %v", command)
	}
	ack := map[string]any{
		"type": "ack", "actionId": "action", "leaseId": lease.ID,
		"sessionId": "session", "runId": "foreign", "windowId": "window",
		"revision": 1, "status": "applied", "future": true, "snapshot": map[string]any{"url": "https://example.test/"},
	}
	sendBrowserDeviceTest(t, ws, ack)
	foreign := receiveBrowserDeviceTest(t, ws)
	requireDeviceMessage(t, foreign, "error")
	if string(foreign["code"]) != `"lease_unavailable"` || len(foreign) != 3 || len(foreign["error"]) <= 2 {
		t.Fatalf("cross-run acknowledgement = %v", foreign)
	}
	ack["runId"] = "run"
	sendBrowserDeviceTest(t, ws, ack)
	select {
	case err := <-outcome:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	sendBrowserDeviceTest(t, ws, map[string]string{"type": "revoke", "leaseId": lease.ID})
	revoked := receiveBrowserDeviceTest(t, ws)
	requireDeviceMessage(t, revoked, "revoked")
	if string(revoked["leaseId"]) != `"`+lease.ID+`"` || bridge.ActiveLease(deviceTestID, lease.ID, lease.Scope) {
		t.Fatalf("revoked frame or lease = %v", revoked)
	}
}

func TestBrowserDeviceRejectsDuplicateFieldsBeforePublishing(t *testing.T) {
	bridge := device.New()
	defer bridge.Close()
	url := serveBrowserDeviceTest(t, bridge, testBrowserDeviceControl{})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	ws, _, err := dialBrowserDevice(ctx, url, deviceTestID, deviceTestHeaders())
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err := ws.Write(ctx, websocket.MessageText, []byte(`{"type":"hello","type":"hello","actions":["observe"]}`)); err != nil {
		t.Fatal(err)
	}
	result := receiveBrowserDeviceTest(t, ws)
	requireDeviceMessage(t, result, "error")
	if string(result["code"]) != `"invalid_message"` || len(bridge.Devices()) != 0 {
		t.Fatalf("invalid registration result = %v, %v", result, bridge.Devices())
	}
}

type testBrowserDeviceDirectoryStore struct{ browsercontract.Store }

func (testBrowserDeviceDirectoryStore) BrowserRuns(_ context.Context, id string) ([]browsercontract.Run, error) {
	if id != "session" {
		return nil, recorderr.ErrNotFound
	}
	return nil, nil
}

func TestBrowserDeviceDirectoryPublishesOnlyReadyDevicesForVisibleSession(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	manager := browser.New(ctx, testBrowserDeviceDirectoryStore{}, nil)
	bridge := manager.DeviceBridge()
	prepared, err := bridge.Prepare(deviceTestID, []device.Kind{device.Observe})
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.Close()
	a := &browserRoutes{browser: manager}
	mux := http.NewServeMux()
	a.registerBrowserDevices(mux)
	get := func(id string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/sessions/"+id+"/browser-devices", nil))
		return rec
	}
	if out := get("session"); out.Code != http.StatusOK || strings.TrimSpace(out.Body.String()) != `{"devices":[]}` {
		t.Fatalf("prepared directory = %d %s", out.Code, out.Body.String())
	}
	if err := prepared.Publish(); err != nil {
		t.Fatal(err)
	}
	if out := get("session"); out.Code != http.StatusOK ||
		strings.TrimSpace(out.Body.String()) != `{"devices":[{"id":"`+deviceTestID+`","provider":"ios_webview","actions":["observe"]}]}` {
		t.Fatalf("ready directory = %d %s", out.Code, out.Body.String())
	}
	if out := get("foreign"); out.Code != http.StatusNotFound {
		t.Fatalf("foreign session directory = %d %s", out.Code, out.Body.String())
	}
	prepared.Close()
	if out := get("session"); out.Code != http.StatusOK || strings.TrimSpace(out.Body.String()) != `{"devices":[]}` {
		t.Fatalf("offline directory = %d %s", out.Code, out.Body.String())
	}
}
