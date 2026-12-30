package http

import (
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"

	"context"
	"encoding/json"
	"github.com/coder/websocket"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestFocusedBrowserStreamAdmitsOnlyCurrentFocus(t *testing.T) {
	frame := browsercontract.StreamFrame{LiveFrame: browsercontract.LiveFrame{TabID: "tab-A"}, ID: strings.Repeat("1", 32), Revision: 2}
	focusID, oldFocusID := strings.Repeat("2", 32), strings.Repeat("3", 32)
	for _, tc := range []struct {
		name      string
		enabled   bool
		kind, key string
		focusID   *string
		code      string
		binding   string
	}{
		{"legacy text", false, "insert_text", "", nil, "", ""},
		{"legacy token", false, "insert_text", "", &focusID, "invalid_action", ""},
		{"bound text", true, "insert_text", "", &focusID, "", focusID},
		{"old token", true, "insert_text", "", &oldFocusID, "stale_focus", ""},
		{"missing token", true, "insert_text", "", nil, "stale_focus", ""},
		{"bound backspace", true, "key", "Backspace", &focusID, "", focusID},
		{"unbound enter", true, "key", "Enter", nil, "stale_focus", ""},
		{"unbound tab", true, "key", "Tab", nil, "", ""},
		{"old escape", true, "key", "Escape", &oldFocusID, "stale_focus", ""},
		{"unbound escape", true, "key", "Escape", nil, "", ""},
		{"unbound click", true, "pointer_click", "", nil, "", ""},
		{"unexpected click token", true, "pointer_click", "", &focusID, "invalid_action", ""},
		{"retain focus on scroll", true, "scroll", "", nil, "", focusID},
		{"retain focus on copy", true, "clipboard_copy", "", nil, "", focusID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			control := browserStreamControl{
				used: make(map[string]struct{}), focusedInput: tc.enabled,
				focus: &browsercontract.LiveFocus{ID: focusID}, focusRevision: frame.Revision,
			}
			control.remember(frame)
			input := browserStreamInput{
				Type: "input", ActionID: "action-1", Revision: frame.Revision, FrameID: frame.ID,
				TabID: frame.TabID, Kind: tc.kind, Key: tc.key, FocusID: tc.focusID,
			}
			if tc.kind == "insert_text" {
				input.Text = "中文"
			}
			if tc.kind == "pointer_click" || tc.kind == "scroll" {
				point := 1
				input.X, input.Y = &point, &point
			}
			action, returned, ack := control.prepare(input)
			if ack.Code != tc.code {
				t.Fatalf("got code %q, want %q", ack.Code, tc.code)
			}
			if tc.code == "" {
				if action.FocusedInput != tc.enabled || action.FocusID != tc.binding || returned.ID != frame.ID {
					t.Fatalf("action = %#v, frame = %#v", action, returned)
				}
				if _, _, duplicate := control.prepare(input); duplicate.Code != "duplicate_input" {
					t.Fatalf("duplicate = %#v", duplicate)
				}
			}
		})
	}
}

func TestBrowserStreamEditableRectsStayInsidePicture(t *testing.T) {
	frame := browsercontract.StreamFrame{LiveFrame: browsercontract.LiveFrame{TabID: "main", Width: 960, Height: 640, Anchor: "document"}}
	valid := browsercontract.EditableRect{X: 1, Y: 2, Width: 6, Height: 10, InputMode: "search"}
	rects := []browsercontract.EditableRect{
		{X: -1, Width: 10, Height: 10, InputMode: "text"},
		{X: 958, Width: 10, Height: 10, InputMode: "text"},
		{Width: 10, Height: 10, InputMode: "page-provided-value"},
		valid,
	}
	for range maxBrowserEditableRects {
		rects = append(rects, valid)
	}
	got := validBrowserEditableRects(frame, rects)
	if len(got) != maxBrowserEditableRects-3 || got[0] != valid {
		t.Fatalf("geometry = %#v", got)
	}
	frame.Anchor = ""
	if got := validBrowserEditableRects(frame, rects); got != nil {
		t.Fatalf("unanchored geometry = %#v", got)
	}
}

func TestFocusedBrowserStreamAckAndLossWire(t *testing.T) {
	const token = "focus-token"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		ctx := r.Context()
		control := browserStreamControl{}
		ack := browserInputAck{
			Type: "input_ack", ActionID: "action-1", Status: "applied",
			Run:   &browsercontract.Snapshot{Run: browsercontract.Run{ID: "run", Revision: 2, Controller: browsercontract.User}},
			focus: &browsercontract.LiveFocus{ID: token, InputMode: "search", EnterKeyHint: "search"},
		}
		if control.writeAck(ctx, conn, ack) != nil {
			return
		}
		control.focusedInput = true
		if control.writeAck(ctx, conn, ack) != nil ||
			control.clearFocus(ctx, conn) != nil || control.clearFocus(ctx, conn) != nil {
			return
		}
		ack.ActionID, ack.focus = "action-2", nil
		_ = control.writeAck(ctx, conn, ack)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	read := func() map[string]json.RawMessage {
		t.Helper()
		_, body, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var message map[string]json.RawMessage
		if err := json.Unmarshal(body, &message); err != nil {
			t.Fatal(err)
		}
		return message
	}
	legacy := read()
	if _, ok := legacy["focus"]; ok {
		t.Fatalf("legacy ack contains focus: %s", legacy["focus"])
	}
	var focused browsercontract.LiveFocus
	confirmed := read()
	if err := json.Unmarshal(confirmed["focus"], &focused); err != nil || focused.ID != token || focused.InputMode != "search" {
		t.Fatalf("focused ack = %s, %v", confirmed["focus"], err)
	}
	loss := read()
	if string(loss["type"]) != `"focus_changed"` || string(loss["focus"]) != "null" || string(loss["previousFocusId"]) != `"focus-token"` {
		t.Fatalf("loss = %s", loss)
	}
	empty := read()
	if string(empty["type"]) != `"input_ack"` || string(empty["focus"]) != "null" {
		t.Fatalf("unfocused ack = %s", empty)
	}
}
