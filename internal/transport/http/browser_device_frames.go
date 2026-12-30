package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"

	"github.com/coder/websocket"
	device "github.com/dearsprout/sprout/internal/features/browser/api/device"
	browsercontract "github.com/dearsprout/sprout/internal/features/browser/api/window"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *browserDeviceSocket) writeError(ctx context.Context, err error) error {
	s.send.Lock()
	defer s.send.Unlock()
	return writeBrowserDeviceError(ctx, s.ws, err)
}

func writeBrowserDeviceError(ctx context.Context, ws *websocket.Conn, err error) error {
	code := browserDeviceErrorCode(err)
	return writeBrowserStreamJSON(ctx, ws, struct {
		Error string `json:"error"`
		Type  string `json:"type"`
		Code  string `json:"code"`
	}{errorText(code), "error", code})
}

func browserDeviceErrorCode(err error) string {
	switch {
	case errors.Is(err, errBrowserDeviceMessage):
		return "invalid_message"
	case errors.Is(err, device.ErrInvalid), errors.Is(err, browsercontract.ErrInvalid), errors.Is(err, recorderr.ErrInvalid):
		return "invalid_action"
	case errors.Is(err, recorderr.ErrNotFound), errors.Is(err, browsercontract.ErrWindowEnded):
		return "not_found"
	case errors.Is(err, device.ErrLease):
		return "lease_unavailable"
	case errors.Is(err, device.ErrStale), errors.Is(err, browsercontract.ErrStale):
		return "stale_reference"
	case errors.Is(err, device.ErrConflict), errors.Is(err, browsercontract.ErrControl), errors.Is(err, recorderr.ErrConflict):
		return "conflict"
	case errors.Is(err, device.ErrBlocked), errors.Is(err, browsercontract.ErrBlocked):
		return "blocked"
	case errors.Is(err, device.ErrBusy), errors.Is(err, browsercontract.ErrBusy):
		return "busy"
	case errors.Is(err, device.ErrCapacity), errors.Is(err, browsercontract.ErrCapacity):
		return "capacity"
	case errors.Is(err, device.ErrUnavailable), errors.Is(err, browsercontract.ErrUnavailable), errors.Is(err, browsercontract.ErrDeviceOffline):
		return "device_unavailable"
	case errors.Is(err, device.ErrUnsupported):
		return "unsupported"
	case errors.Is(err, device.ErrRejected):
		return "rejected"
	case errors.Is(err, device.ErrOutcomeUnknown), errors.Is(err, browsercontract.ErrOutcomeUnknown):
		return "outcome_unknown"
	default:
		return "unavailable"
	}
}

type browserDeviceFrame struct {
	kind    string
	payload []byte
	fields  map[string]json.RawMessage
}

func readBrowserDeviceFrame(ctx context.Context, ws *websocket.Conn) (browserDeviceFrame, error) {
	kind, payload, err := ws.Read(ctx)
	if err != nil {
		return browserDeviceFrame{}, err
	}
	if kind != websocket.MessageText || !utf8.Valid(payload) {
		return browserDeviceFrame{}, errBrowserDeviceMessage
	}
	frame := browserDeviceFrame{payload: payload, fields: make(map[string]json.RawMessage)}
	d := json.NewDecoder(bytes.NewReader(payload))
	if opener, err := d.Token(); err != nil || opener != json.Delim('{') {
		return browserDeviceFrame{}, errBrowserDeviceMessage
	}
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok || frame.fields[name] != nil {
			return browserDeviceFrame{}, errBrowserDeviceMessage
		}
		var raw json.RawMessage
		if err := d.Decode(&raw); err != nil {
			return browserDeviceFrame{}, errBrowserDeviceMessage
		}
		frame.fields[name] = raw
	}
	if closer, err := d.Token(); err != nil || closer != json.Delim('}') {
		return browserDeviceFrame{}, errBrowserDeviceMessage
	}
	if _, err := d.Token(); err != io.EOF {
		return browserDeviceFrame{}, errBrowserDeviceMessage
	}
	if err := json.Unmarshal(frame.fields["type"], &frame.kind); err != nil || frame.kind == "" {
		return browserDeviceFrame{}, errBrowserDeviceMessage
	}
	return frame, nil
}

func (frame browserDeviceFrame) decode(result any, names ...string) bool {
	// Ignore extra keys without allowing differently cased names to shadow scope IDs.
	known := make(map[string]json.RawMessage, len(names))
	for _, name := range names {
		if v, ok := frame.fields[name]; ok {
			known[name] = v
		}
	}
	data, err := json.Marshal(known)
	return err == nil && json.Unmarshal(data, result) == nil
}

func (frame browserDeviceFrame) decodeLease(result any, allowed ...string) bool {
	for field := range frame.fields {
		valid := false
		for _, name := range allowed {
			if field == name {
				valid = true
				break
			}
		}
		if !valid {
			return false
		}
	}
	d := json.NewDecoder(bytes.NewReader(frame.payload))
	d.DisallowUnknownFields()
	return d.Decode(result) == nil
}
