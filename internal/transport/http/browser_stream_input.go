package http

import (
	browsercontract "github.com/dearsprout/sprout/internal/features/browser/api/window"

	"context"
	"errors"
	"github.com/coder/websocket"
	browser "github.com/dearsprout/sprout/internal/features/browser/api"
	"reflect"
	"time"
)

type browserStreamInput struct {
	Type      string  `json:"type"`
	ActionID  string  `json:"actionId"`
	Revision  int64   `json:"revision"`
	FrameID   string  `json:"frameId"`
	TabID     string  `json:"tabId"`
	Kind      string  `json:"kind"`
	GestureID string  `json:"gestureId,omitempty"`
	X         *int    `json:"x,omitempty"`
	Y         *int    `json:"y,omitempty"`
	ToX       *int    `json:"toX,omitempty"`
	ToY       *int    `json:"toY,omitempty"`
	DeltaX    int     `json:"deltaX,omitempty"`
	DeltaY    int     `json:"deltaY,omitempty"`
	Text      string  `json:"text,omitempty"`
	Key       string  `json:"key,omitempty"`
	FocusID   *string `json:"focusId,omitempty"`
}

type browserInputAck struct {
	Type          string                    `json:"type"`
	ActionID      string                    `json:"actionId"`
	Status        string                    `json:"status"`
	Run           *browsercontract.Snapshot `json:"run,omitempty"`
	Error         string                    `json:"error,omitempty"`
	Code          string                    `json:"code,omitempty"`
	ClipboardText *string                   `json:"clipboardText,omitempty"`
	kind          string
	focus         *browsercontract.LiveFocus
}

type browserStreamControl struct {
	used            map[string]struct{}
	frames          [16]browsercontract.StreamFrame
	next            int
	focusedInput    bool
	focus           *browsercontract.LiveFocus
	focusRevision   int64
	sequence        uint64
	gestureID       string
	pointerFrame    browsercontract.StreamFrame
	pointerDeadline time.Time
}

func (c *browserStreamControl) remember(frame browsercontract.StreamFrame) {
	frame.JPEG = nil
	c.frames[c.next] = frame
	c.next = (c.next + 1) % len(c.frames)
}

func (c *browserStreamControl) prepare(input browserStreamInput) (browsercontract.LiveInput, browsercontract.StreamFrame, browserInputAck) {
	ack := browserInputAck{Type: "input_ack", ActionID: input.ActionID, Status: "rejected", kind: input.Kind}
	action, valid := input.action()
	acceptsFocus := action.Kind == "insert_text" || action.Kind == "clipboard_paste" || action.Kind == "key"
	if input.FocusID != nil && (!c.focusedInput || !acceptsFocus) {
		valid = false
	}
	if !valid {
		ack.Code = "invalid_action"
		return action, browsercontract.StreamFrame{}, ack
	}
	if _, exists := c.used[input.ActionID]; exists {
		ack.Code = "duplicate_input"
		return action, browsercontract.StreamFrame{}, ack
	}
	// Never evict accepted IDs. A client that reaches this bound can
	// acquire a new ticket, but its old frames cannot dispatch again.
	if len(c.used) >= 4096 {
		ack.Code = "capacity"
		return action, browsercontract.StreamFrame{}, ack
	}
	c.used[input.ActionID] = struct{}{}
	if c.focusedInput {
		action.FocusedInput = true
		if input.FocusID != nil {
			action.FocusID = *input.FocusID
		} else if c.focus != nil && c.focusRevision == input.Revision {
			switch action.Kind {
			case "scroll", "pointer_drag", "clipboard_copy":
				action.FocusID = c.focus.ID
			}
		}
		requiresFocus := acceptsFocus && action.Key != "Tab" && action.Key != "Escape"
		if (requiresFocus || input.FocusID != nil) &&
			(c.focus == nil || c.focus.ID != action.FocusID || c.focusRevision != input.Revision) {
			ack.Code = "stale_focus"
			return action, browsercontract.StreamFrame{}, ack
		}
	}
	if input.Kind == "pointer_move" || input.Kind == "pointer_up" {
		frame := c.pointerFrame
		if c.gestureID != input.GestureID || frame.ID != input.FrameID || frame.TabID != input.TabID || frame.Revision != input.Revision {
			ack.Code = "stale_gesture"
		}
		if ack.Code == "" {
			c.pointerDeadline = time.Now().Add(5 * time.Second)
		}
		return action, frame, ack
	}
	if c.gestureID != "" {
		ack.Code = "gesture_active"
		return action, browsercontract.StreamFrame{}, ack
	}
	for _, frame := range c.frames {
		if frame.ID != input.FrameID || frame.Revision != input.Revision || frame.TabID != input.TabID {
			continue
		}
		if input.Kind == "pointer_down" {
			c.gestureID, c.pointerFrame = input.GestureID, frame
			c.pointerDeadline = time.Now().Add(5 * time.Second)
		}
		return action, frame, ack
	}
	ack.Code = "stale_reference"
	return action, browsercontract.StreamFrame{}, ack
}

func (a *browserRoutes) applyBrowserInput(ctx context.Context, viewer *browser.LiveSubscription, frame browsercontract.StreamFrame, action browsercontract.LiveInput, ack browserInputAck) browserInputAck {
	run, result, err := a.browser.ApplyLiveInput(ctx, viewer, frame, ack.ActionID, action)
	if run.ID != "" {
		ack.Run = &run
	}
	switch {
	case err == nil:
		ack.Status = "applied"
		ack.ClipboardText = result.ClipboardText
		if action.FocusedInput {
			ack.focus = result.Focus
		}
	case errors.Is(err, browsercontract.ErrOutcomeUnknown):
		ack.Status, ack.Code = "outcome_unknown", "outcome_unknown"
	default:
		ack.Code = browsercontract.ErrorCode(err)
	}
	return ack
}

func (c *browserStreamControl) writeAck(ctx context.Context, conn *websocket.Conn, ack browserInputAck) error {
	if ack.Code != "" {
		ack.Error = errorText(ack.Code)
	}
	if ack.kind == "pointer_up" || (ack.kind == "pointer_down" || ack.kind == "pointer_move") && ack.Status != "applied" {
		c.gestureID = ""
		c.pointerFrame = browsercontract.StreamFrame{}
	}

	if !c.focusedInput {
		return writeBrowserStreamJSON(ctx, conn, ack)
	}
	focus := ack.focus
	if ack.Run == nil || ack.Run.Controller != browsercontract.User || ack.Status != "applied" {
		focus = nil
	}
	err := writeBrowserStreamJSON(ctx, conn, struct {
		browserInputAck
		Focus *browsercontract.LiveFocus `json:"focus"`
	}{ack, focus})
	if err == nil {
		c.focus = focus
		c.focusRevision = 0
		if focus != nil {
			c.focusRevision = ack.Run.Revision
		}
	}
	return err
}

func (c *browserStreamControl) clearFocus(ctx context.Context, conn *websocket.Conn) error {
	if c.focus == nil {
		return nil
	}
	previous := c.focus.ID
	c.focus, c.focusRevision = nil, 0
	return writeBrowserStreamJSON(ctx, conn, struct {
		Type            string                     `json:"type"`
		Focus           *browsercontract.LiveFocus `json:"focus"`
		PreviousFocusID string                     `json:"previousFocusId"`
	}{Type: "focus_changed", PreviousFocusID: previous})
}

func (in browserStreamInput) action() (browsercontract.LiveInput, bool) {
	if in.Type != "input" || len(in.ActionID) > 128 || !isID(in.ActionID) ||
		in.Revision < 1 || len(in.FrameID) != 32 || len(in.TabID) == 0 || len(in.TabID) > 128 {
		return browsercontract.LiveInput{}, false
	}
	pointer := in.Kind == "pointer_down" || in.Kind == "pointer_move" || in.Kind == "pointer_up"
	if pointer && (!isID(in.GestureID) || len(in.GestureID) > 128) || !pointer && in.GestureID != "" {
		return browsercontract.LiveInput{}, false
	}
	action := browsercontract.LiveInput{Kind: in.Kind, GestureID: in.GestureID}
	switch in.Kind {
	case "pointer_click", "pointer_down", "pointer_move", "pointer_up", "scroll", "pointer_drag":
		if in.X == nil || in.Y == nil || in.Text != "" || in.Key != "" {
			return browsercontract.LiveInput{}, false
		}
		action.X, action.Y = *in.X, *in.Y
		if in.Kind == "pointer_drag" {
			if in.ToX == nil || in.ToY == nil {
				return browsercontract.LiveInput{}, false
			}
			action.ToX, action.ToY = *in.ToX, *in.ToY
		} else if in.ToX != nil || in.ToY != nil {
			return browsercontract.LiveInput{}, false
		}
		if in.Kind == "scroll" {
			action.DeltaX, action.DeltaY = in.DeltaX, in.DeltaY
		} else if in.DeltaX != 0 || in.DeltaY != 0 {
			return browsercontract.LiveInput{}, false
		}
	case "insert_text", "key", "clipboard_copy", "clipboard_paste":
		if in.X != nil || in.Y != nil || in.ToX != nil || in.ToY != nil || in.DeltaX != 0 || in.DeltaY != 0 {
			return browsercontract.LiveInput{}, false
		}
		if in.Kind == "key" {
			action.Key = in.Key
		} else if in.Key != "" {
			return browsercontract.LiveInput{}, false
		}
		if in.Kind == "insert_text" || in.Kind == "clipboard_paste" {
			action.Text = in.Text
		} else if in.Text != "" {
			return browsercontract.LiveInput{}, false
		}
	default:
		return browsercontract.LiveInput{}, false
	}
	return action, true
}

// The reader and bounded queue never wait for Chromium or frame writes. Only
// intermediate motion can be shed under pressure; button edges retain order.
func readBrowserInputs(ctx context.Context, conn *websocket.Conn, stop context.CancelFunc) <-chan browserStreamInput {
	raw := make(chan browserStreamInput)
	output := make(chan browserStreamInput)
	go func() {
		defer stop()
		for {
			var input browserStreamInput
			if err := readBrowserStreamJSON(ctx, conn, &input); err != nil {
				return
			}
			select {
			case raw <- input:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		defer stop()
		queue := make([]browserStreamInput, 0, 64)
		for {
			var send chan browserStreamInput
			var first browserStreamInput
			if len(queue) > 0 {
				send, first = output, queue[0]
			}
			select {
			case <-ctx.Done():
				return
			case in := <-raw:
				var ok bool
				queue, ok = enqueueBrowserInput(queue, in)
				if !ok {
					return
				} // Edge flood terminates control; cleanup releases the button.
			case send <- first:
				queue[0] = browserStreamInput{}
				queue = queue[1:]
			}
		}
	}()
	return output
}

func enqueueBrowserInput(queue []browserStreamInput, in browserStreamInput) ([]browserStreamInput, bool) {
	const capacity = 64
	if len(queue) >= capacity {
		// Retain the newest queued point before up. Never remove an edge or move
		// across an intervening input; there is no synthetic interpolation.
		dropped := -1
		for i := 0; i+1 < len(queue); i++ {
			if queue[i].Kind == "pointer_move" && queue[i+1].Kind == "pointer_move" && queue[i].GestureID == queue[i+1].GestureID {
				dropped = i
				break
			}
		}
		if dropped < 0 {
			if in.Kind == "pointer_move" && queue[len(queue)-1].Kind == "pointer_move" && queue[len(queue)-1].GestureID == in.GestureID {
				queue[len(queue)-1] = in
				return queue, true
			}
			return queue, false
		}
		copy(queue[dropped:], queue[dropped+1:])
		queue = queue[:len(queue)-1]
	}
	return append(queue, in), true
}

// Focus updates include geometry even when the same field moves during scroll.
func (c *browserStreamControl) updateFocus(ctx context.Context, conn *websocket.Conn, focus *browsercontract.LiveFocus, revision int64) error {
	if focus == nil {
		return c.clearFocus(ctx, conn)
	}
	if reflect.DeepEqual(c.focus, focus) && c.focusRevision == revision {
		return nil
	}
	previous := ""
	if c.focus != nil && c.focus.ID != focus.ID {
		previous = c.focus.ID
	}
	if err := writeBrowserStreamJSON(ctx, conn, struct {
		Type            string                     `json:"type"`
		Focus           *browsercontract.LiveFocus `json:"focus"`
		Revision        int64                      `json:"revision"`
		PreviousFocusID string                     `json:"previousFocusId,omitempty"`
	}{"focus_changed", focus, revision, previous}); err != nil {
		return err
	}
	c.focus, c.focusRevision = focus, revision
	return nil
}
