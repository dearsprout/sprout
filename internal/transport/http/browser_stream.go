package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	browser "github.com/dearsprout/sprout/internal/features/browser/api"
	browsercontract "github.com/dearsprout/sprout/internal/features/browser/api/window"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const (
	browserStreamProtocol      = "sprout.browser.v1"
	browserFocusSampleInterval = 125 * time.Millisecond
	browserFocusSampleTimeout  = 45 * time.Millisecond
	maxBrowserEditableRects    = 16
)

type browserStreamTicket struct {
	session      string
	run          string
	mode         browsercontract.StreamMode
	revision     int64
	expiry       time.Time
	focusedInput bool
}

type browserStreamTickets struct {
	mu        sync.Mutex
	available map[string]browserStreamTicket
}

func (t *browserStreamTickets) issue(run browsercontract.Snapshot, mode browsercontract.StreamMode, focusedInput bool) (string, time.Time, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	for id, ticket := range t.available {
		if !ticket.expiry.After(now) {
			delete(t.available, id)
		}
	}
	if len(t.available) >= 64 {
		return "", time.Time{}, false
	}
	id, expiry := recorderr.NewID(), now.Add(15*time.Second).UTC()
	t.available[id] = browserStreamTicket{
		session: run.SessionID, run: run.ID, mode: mode, revision: run.Revision, expiry: expiry,
		focusedInput: focusedInput && mode == browsercontract.StreamControl && run.FocusedInput,
	}
	return id, expiry, true
}

func (t *browserStreamTickets) consume(id, session, run string) (browserStreamTicket, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	ticket, ok := t.available[id]
	if !ok || ticket.session != session || ticket.run != run || !ticket.expiry.After(time.Now()) {
		return browserStreamTicket{}, false
	}
	delete(t.available, id)
	return ticket, true
}

// A supplied viewport needs both integers. Keep absence distinct from null
// and zero, and clamp even integers too large for a machine word.
type streamViewport struct {
	browsercontract.Viewport
	supplied bool
}

func (v streamViewport) requested() *browsercontract.Viewport {
	if !v.supplied {
		return nil
	}
	return &v.Viewport
}

func (v *streamViewport) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return browsercontract.ErrInvalid
	}
	var size browsercontract.Viewport
	for key, out := range map[string]*int{"width": &size.Width, "height": &size.Height} {
		raw := fields[key]
		if len(raw) == 0 {
			return browsercontract.ErrInvalid
		}
		for _, c := range raw {
			if c < '0' || c > '9' {
				return browsercontract.ErrInvalid
			}
			*out = min(10000, *out*10+int(c-'0'))
		}
	}
	v.Viewport, v.supplied = size, true
	return nil
}

func (a *browserRoutes) registerBrowserStreams(mux *http.ServeMux) {
	tickets := browserStreamTickets{available: make(map[string]browserStreamTicket)}
	pending := make(chan struct{}, 32)
	const route = "/api/v1/sessions/{id}/browser-runs/{run}"
	mux.HandleFunc("POST "+route+"/stream-tickets", func(w http.ResponseWriter, r *http.Request) {
		session, run := r.PathValue("id"), r.PathValue("run")
		if !validID(w, session) || !validID(w, run) {
			return
		}
		var input struct {
			Mode         browsercontract.StreamMode `json:"mode"`
			FocusedInput bool                       `json:"focusedInput,omitempty"`
			Viewport     streamViewport             `json:"viewport,omitzero"`
		}
		if !readJSON(w, r, &input) {
			return
		}
		if input.FocusedInput && input.Mode != browsercontract.StreamControl {
			a.browserError(w, r, browsercontract.ErrInvalid)
			return
		}
		snapshot, err := a.browser.LiveStreamSnapshot(r.Context(), session, run, input.Mode, input.Viewport.requested())
		if err != nil {
			a.browserError(w, r, err)
			return
		}
		ticket, expiry, ok := tickets.issue(snapshot, input.Mode, input.FocusedInput)
		if !ok {
			a.browserError(w, r, browsercontract.ErrCapacity)
			return
		}
		writeJSON(w, http.StatusCreated, struct {
			Ticket    string    `json:"ticket"`
			ExpiresAt time.Time `json:"expiresAt"`
		}{ticket, expiry})
	})
	mux.HandleFunc("GET "+route+"/stream", func(w http.ResponseWriter, r *http.Request) {
		session, run := r.PathValue("id"), r.PathValue("run")
		if !validID(w, session) || !validID(w, run) {
			return
		}
		if _, err := a.browser.LiveStreamSnapshot(r.Context(), session, run, browsercontract.StreamObserve, nil); err != nil {
			a.browserError(w, r, err)
			return
		}
		select {
		case pending <- struct{}{}:
			defer func() { <-pending }()
		default:
			a.browserError(w, r, browsercontract.ErrCapacity)
			return
		}

		// The outer API handler verifies the request Host and Origin.
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{browserStreamProtocol}})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		conn.SetReadLimit(64 << 10)
		a.serveBrowserStream(r.Context(), conn, &tickets, session, run)
	})
}

func (a *browserRoutes) serveBrowserStream(ctx context.Context, conn *websocket.Conn, tickets *browserStreamTickets, session, id string) {
	if conn.Subprotocol() != browserStreamProtocol {
		_ = conn.Close(websocket.StatusPolicyViolation, "invalid_subprotocol")
		return
	}
	var hello struct {
		Type   string `json:"type"`
		Ticket string `json:"ticket"`
	}
	readCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	err := readBrowserStreamJSON(readCtx, conn, &hello)
	cancel()
	if err != nil || hello.Type != "hello" {
		_ = conn.Close(websocket.StatusPolicyViolation, "invalid_hello")
		return
	}
	ticket, ok := tickets.consume(hello.Ticket, session, id)
	if !ok {
		_ = conn.Close(websocket.StatusPolicyViolation, "invalid_ticket")
		return
	}
	viewer, err := a.browser.SubscribeFrames(ctx, session, id, ticket.mode, ticket.revision)
	if err != nil {
		_ = conn.Close(websocket.StatusPolicyViolation, browsercontract.ErrorCode(err))
		return
	}
	defer viewer.Close()
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = a.browser.ReleaseLivePointer(cleanup, viewer)
	}()
	focusedInput := ticket.focusedInput && viewer.Run.FocusedInput
	if err := writeBrowserStreamJSON(ctx, conn, struct {
		Type                 string                     `json:"type"`
		Mode                 browsercontract.StreamMode `json:"mode"`
		Run                  browsercontract.Snapshot   `json:"run"`
		FocusedInput         bool                       `json:"focusedInput,omitempty"`
		PointerInput         bool                       `json:"pointerInput"`
		PointerIdleTimeoutMS int                        `json:"pointerIdleTimeoutMs"`
	}{"ready", ticket.mode, viewer.Run, focusedInput, viewer.PointerInput, 5000}); err != nil {
		return
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	go browserStreamHeartbeat(ctx, conn, stop)
	if ticket.mode == browsercontract.StreamControl {
		control := &browserStreamControl{used: make(map[string]struct{}), focusedInput: focusedInput}
		inputs := readBrowserInputs(ctx, conn, stop)
		a.browserStreamLoop(ctx, conn, viewer, control, inputs)
		return
	}
	a.browserStreamLoop(conn.CloseRead(ctx), conn, viewer, nil, nil)
}

func browserStreamHeartbeat(ctx context.Context, conn *websocket.Conn, stop context.CancelFunc) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pingCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			err := conn.Ping(pingCtx)
			cancel()
			if err != nil {
				stop()
				return
			}
		}
	}
}

func (a *browserRoutes) browserStreamLoop(ctx context.Context, conn *websocket.Conn, viewer *browser.LiveSubscription, control *browserStreamControl, inputs <-chan browserStreamInput) {
	var pending <-chan browserInputAck
	var inspectionTicks <-chan time.Time
	var latest browsercontract.StreamFrame
	var nextSample time.Time
	var retryHints bool
	if control != nil {
		ticker := time.NewTicker(browserFocusSampleInterval)
		defer ticker.Stop()
		inspectionTicks = ticker.C
	}
	writeFrame := func(frame browsercontract.StreamFrame, editables []browsercontract.EditableRect) error {
		if control != nil {
			// Even a cached frame sent again has a connection-local input reference.
			frame.ID = recorderr.NewID()
			if control.focusedInput {
				control.sequence++
				frame.Sequence = control.sequence
			}
		}
		if err := writeBrowserFrame(ctx, conn, frame, control != nil, editables); err != nil {
			return err
		}
		if control != nil {
			control.remember(frame)
		}
		return nil
	}
	sample := func(frame browsercontract.StreamFrame) ([]browsercontract.EditableRect, bool, error) {
		nextSample = time.Now().Add(browserFocusSampleInterval)
		var focusID string
		if control.focus != nil && frame.Revision >= control.focusRevision {
			focusID = control.focus.ID
		}
		sampleCtx, cancel := context.WithTimeout(ctx, browserFocusSampleTimeout)
		view, err := a.browser.InspectLiveFocus(sampleCtx, viewer, frame, focusID)
		cancel()
		if err != nil {
			if errors.Is(err, browsercontract.ErrStaleFocus) || errors.Is(err, browsercontract.ErrControl) || errors.Is(err, browsercontract.ErrWindowEnded) {
				if writeErr := control.clearFocus(ctx, conn); writeErr != nil {
					return nil, false, writeErr
				}
			}
			return nil, false, nil
		}
		if err := control.updateFocus(ctx, conn, view.Focus, frame.Revision); err != nil {
			return nil, false, err
		}
		return validBrowserEditableRects(frame, view.Editables), true, nil
	}
	for {
		availableInputs := inputs
		if pending != nil {
			availableInputs = nil
		}
		select {
		case <-ctx.Done():
			return
		case input := <-availableInputs:
			action, frame, ack := control.prepare(input)
			if ack.Code != "" {
				if control.gestureID != "" && (input.Kind == "pointer_down" || input.Kind == "pointer_move" || input.Kind == "pointer_up") {
					_ = a.browser.ReleaseLivePointer(ctx, viewer)
				}
				if err := control.writeAck(ctx, conn, ack); err != nil {
					return
				}
				continue
			}
			result := make(chan browserInputAck, 1)
			pending = result
			// Only one input can be pending. Keep forwarding completed
			// frames while Chromium is processing the action and receipt.
			go func() { result <- a.applyBrowserInput(ctx, viewer, frame, action, ack) }()
		case ack := <-pending:
			if ack.Status != "applied" && control.gestureID != "" {
				_ = a.browser.ReleaseLivePointer(ctx, viewer)
			}
			if err := control.writeAck(ctx, conn, ack); err != nil {
				return
			}
			pending = nil
		case <-inspectionTicks:
			if pending == nil && control.gestureID != "" && !time.Now().Before(control.pointerDeadline) {
				cleanup, cancel := context.WithTimeout(ctx, time.Second)
				_ = a.browser.ReleaseLivePointer(cleanup, viewer)
				cancel()
				gesture := control.gestureID
				control.gestureID, control.pointerFrame = "", browsercontract.StreamFrame{}
				if err := writeBrowserStreamJSON(ctx, conn, struct {
					Type      string `json:"type"`
					GestureID string `json:"gestureId"`
					Code      string `json:"code"`
					Error     string `json:"error"`
				}{"pointer_cancelled", gesture, "idle_timeout", errorText("idle_timeout")}); err != nil {
					return
				}
			}
			if !control.focusedInput || pending != nil || control.gestureID != "" || latest.ID == "" || time.Now().Before(nextSample) {
				continue
			}
			editables, inspected, err := sample(latest)
			if err != nil {
				return
			}
			if retryHints && inspected {
				retryHints = false
				if len(editables) > 0 && writeFrame(latest, editables) != nil {
					return
				}
			}
		case frame, open := <-viewer.Frames:
			if !open {
				if control != nil && control.clearFocus(ctx, conn) != nil {
					return
				}
				_ = writeBrowserStreamJSON(ctx, conn, struct {
					Type  string `json:"type"`
					Code  string `json:"code"`
					Error string `json:"error"`
				}{"ended", "stream_unavailable", errorText("stream_unavailable")})
				_ = conn.Close(websocket.StatusNormalClosure, "stream_unavailable")
				return
			}
			var editables []browsercontract.EditableRect
			if inspectionTicks != nil && control.focusedInput {
				latest = frame
				retryHints = frame.Anchor != ""
				if retryHints && pending == nil && control.gestureID == "" && !time.Now().Before(nextSample) {
					var inspected bool
					var err error
					editables, inspected, err = sample(frame)
					if err != nil {
						return
					}
					retryHints = !inspected
				}
			}
			if err := writeFrame(frame, editables); err != nil {
				return
			}
		}
	}
}
