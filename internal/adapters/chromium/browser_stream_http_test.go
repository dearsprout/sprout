package chromium

import (
	sqlitepkg "github.com/dearsprout/sprout/internal/adapters/sqlite"
	policies "github.com/dearsprout/sprout/internal/bootstrap/policies"

	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"

	"path/filepath"

	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"github.com/coder/websocket"
	"github.com/dearsprout/sprout/internal/capabilities/browser"

	server "github.com/dearsprout/sprout/internal/transport/http"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBrowserLiveHTTP(t *testing.T) {
	chrome := os.Getenv("SPROUT_TEST_CHROMIUM")
	if chrome == "" {
		t.Skip("requires an explicit isolated Chromium executable")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<!doctype html><title>Live fixture</title>"+
			"<div id=marker style='position:fixed;left:16px;top:16px;width:32px;height:32px;background:#0000ff'></div>"+
			"<button id=button style='position:fixed;left:64px;top:64px;width:160px;height:40px'>change marker</button>"+
			"<input id=entry aria-label='test entry' style='position:fixed;left:64px;top:125px;width:200px;height:40px'>"+
			"<input id=focused aria-label='focused entry' inputmode=search enterkeyhint=search style='position:fixed;left:64px;top:175px;width:200px;height:40px'>"+
			"<div id=counter style='position:fixed;top:220px'>0</div>"+
			"<div id=dragbox style='position:fixed;left:330px;top:30px;width:100px;height:100px;background:gray'></div>"+
			"<script>let count=0;setInterval(()=>counter.textContent=++count,100);"+
			"dragbox.onpointerdown=e=>{dragbox.setPointerCapture(e.pointerId);marker.style.background='#ff0000'};dragbox.onpointerup=()=>marker.style.background='#0000ff';"+
			"let red=false;button.onclick=()=>{red=!red;marker.style.background=red?'#ff0000':'#0000ff'};"+
			"entry.oninput=()=>{if(entry.value==='验收42')marker.style.background='#00ff00';"+
			"if(entry.value.includes('不得落入'))marker.style.background='#ff0000'};"+
			"focused.oninput=()=>{if(focused.value==='焦点验收'){marker.style.background='#ffff00';setTimeout(()=>entry.focus(),400)}"+
			"if(focused.value.includes('不得落入'))marker.style.background='#ff0000'}</script>")
	}))
	defer fixture.Close()
	store, err := sqlitepkg.Open(ctx, filepath.Join(t.TempDir(), "browser.sqlite"), policies.New())
	liveCheck(t, err)
	defer store.Close()
	liveCheck(t, store.Migrate(ctx))
	launcher := New(Config{Executable: chrome})
	launcher.testHosts = map[string]string{"live-browser.test:80": strings.TrimPrefix(fixture.URL, "http://")}
	lifetime, stop := context.WithCancel(ctx)
	manager := browser.New(lifetime, store, launcher)
	defer func() { stop(); manager.Wait() }()
	session, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	liveCheck(t, err)
	other, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp})
	liveCheck(t, err)
	id := recorderr.NewID()
	opened, _, err := manager.OpenManual(ctx, session.ID, id)
	liveCheck(t, err)
	current, err := manager.Act(ctx, session.ID, id, browsercontract.User, browsercontract.Action{
		Kind: "navigate", URL: "http://live-browser.test/", Revision: opened.Run.Revision,
	})
	liveCheck(t, err)
	api := httptest.NewServer(server.New(store, server.Config{Browser: manager}))
	defer api.Close()
	const prefix = "/api/v1/sessions/"
	base := prefix + session.ID + "/browser-runs/" + id
	request := func(method, path, body, origin string, status int) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, api.URL+path, strings.NewReader(body))
		liveCheck(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		res, err := api.Client().Do(req)
		liveCheck(t, err)
		defer res.Body.Close()
		payload, err := io.ReadAll(res.Body)
		liveCheck(t, err)
		if res.StatusCode != status {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, res.StatusCode, status, payload)
		}
		return payload
	}
	request("POST", prefix+other.ID+"/browser-runs/"+id+"/stream-tickets", `{"mode":"observe"}`, api.URL, 404)
	request("POST", base+"/stream-tickets", `{"mode":"observe"}`, "http://other.example", 403)
	request("POST", base+"/stream-tickets", `{"mode":"observe","focusedInput":true}`, api.URL, 400)
	getTicket := func(mode string) string {
		t.Helper()
		var result struct{ Ticket string }
		liveCheck(t, json.Unmarshal(request("POST", base+"/stream-tickets", `{"mode":"`+mode+`"}`, api.URL, 201), &result))
		return result.Ticket
	}
	dial := func(ticket string) *websocket.Conn {
		t.Helper()
		conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(api.URL, "http")+base+"/stream",
			&websocket.DialOptions{Subprotocols: []string{"sprout.browser.v1"}, HTTPHeader: http.Header{"Origin": {api.URL}}})
		liveCheck(t, err)
		t.Cleanup(func() { _ = conn.CloseNow() })
		liveCheck(t, conn.Write(ctx, websocket.MessageText, []byte(`{"type":"hello","ticket":"`+ticket+`"}`)))
		return conn
	}
	observeAt := time.Now()
	observerTicket := getTicket("observe")
	observer := dial(observerTicket)
	readLiveReady(t, ctx, observer, "observe")
	readLiveHTTPFrame(t, ctx, observer)
	observeLatency := time.Since(observeAt)
	duplicate := dial(observerTicket)
	_, _, err = duplicate.Read(ctx)
	if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("used observe ticket returned %v", err)
	}
	firstAt := time.Now()
	controller := dial(getTicket("control"))
	if readLiveReady(t, ctx, controller, "control") {
		t.Fatal("legacy control negotiated focused input")
	}
	frame, _ := readLiveHTTPFrame(t, ctx, controller)
	firstLatency := time.Since(firstAt)
	for !frame.Interactive {
		frame, _ = readLiveHTTPFrame(t, ctx, controller)
	}
	card, err := png.Decode(bytes.NewReader(request("GET", base+"/preview", "", api.URL, 200)))
	liveCheck(t, err)
	if _, _, b, _ := card.At(26, 26).RGBA(); b < 0xc000 {
		t.Fatal("card did not show the blue marker during live control")
	}
	intervals := make([]time.Duration, 0, 30)
	lastFrame := time.Now()
	for range 30 {
		next, _ := readLiveHTTPFrame(t, ctx, controller)
		now := time.Now()
		if next.Sequence <= frame.Sequence {
			t.Fatalf("non-increasing frame sequence: %d -> %d", frame.Sequence, next.Sequence)
		}
		intervals = append(intervals, now.Sub(lastFrame))
		lastFrame, frame = now, next
	}
	blocked := dial(getTicket("control"))
	if _, _, err := blocked.Read(ctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("second writer returned %v", err)
	}

	type inputAck struct {
		Type, ActionID, Status, Code string
		Focus                        *browsercontract.LiveFocus
	}
	apply := func(frame liveHTTPHeader, id string, args map[string]any, want string, onFrame func(liveHTTPHeader, image.Image)) inputAck {
		t.Helper()
		args["type"], args["actionId"] = "input", id
		args["frameId"], args["tabId"], args["revision"] = frame.ID, frame.Tab, frame.Revision
		payload, err := json.Marshal(args)
		liveCheck(t, err)
		liveCheck(t, controller.Write(ctx, websocket.MessageText, payload))
		for {
			kind, payload, err := controller.Read(ctx)
			liveCheck(t, err)
			if kind != websocket.MessageText {
				if onFrame != nil {
					onFrame(decodeLiveHTTPFrame(t, kind, payload))
				}
				continue
			}
			var ack inputAck
			liveCheck(t, json.Unmarshal(payload, &ack))
			if ack.Type == "focus_changed" {
				continue
			}
			if ack.Type != "input_ack" || ack.ActionID != id || ack.Status != want {
				t.Fatalf("input %s: %+v", id, ack)
			}
			return ack
		}
	}
	// A real abrupt WS disconnect must release the native button, not just
	// clear server bookkeeping. The fixture paints blue only on pointerup.
	apply(frame, "drag-down", map[string]any{"kind": "pointer_down", "gestureId": "disconnect-drag", "x": 350, "y": 60}, "applied", nil)
	red := false
	for !red {
		_, picture := readLiveHTTPFrame(t, ctx, controller)
		r, _, _, _ := picture.At(26, 26).RGBA()
		red = r > 0xc000
	}
	red = false
	for !red {
		_, picture := readLiveHTTPFrame(t, ctx, observer)
		r, _, _, _ := picture.At(26, 26).RGBA()
		red = r > 0xc000
	}
	liveCheck(t, controller.CloseNow())
	// Wait through the independent observer until release reaches Chromium.
	blue := false
	for !blue {
		_, picture := readLiveHTTPFrame(t, ctx, observer)
		_, _, b, _ := picture.At(26, 26).RGBA()
		blue = b > 0xc000
	}
	controller = dial(getTicket("control"))
	readLiveReady(t, ctx, controller, "control")
	clicks := make([]time.Duration, 0, 30)
	for i := range 30 {
		for frame, _ = readLiveHTTPFrame(t, ctx, controller); !frame.Interactive; {
			frame, _ = readLiveHTTPFrame(t, ctx, controller)
		}
		clickAt := time.Now()
		id := "click-" + string(rune('A'+i))
		var visible time.Time
		marker := func(next liveHTTPHeader, picture image.Image) {
			frame = next
			r, _, b, _ := picture.At(26, 26).RGBA()
			if visible.IsZero() && (i%2 == 0 && r > 0xc000 || i%2 == 1 && b > 0xc000) {
				visible = time.Now()
			}
		}
		apply(frame, id, map[string]any{"kind": "pointer_click", "x": 90, "y": 80}, "applied", marker)
		for visible.IsZero() {
			marker(readLiveHTTPFrame(t, ctx, controller))
		}
		clicks = append(clicks, visible.Sub(clickAt))
	}
	apply(frame, "click-A", map[string]any{"kind": "pointer_click", "x": 90, "y": 80}, "rejected", nil)
	apply(frame, "focus", map[string]any{"kind": "pointer_click", "x": 110, "y": 148}, "applied", nil)
	green := false
	marker := func(_ liveHTTPHeader, picture image.Image) {
		_, g, _, _ := picture.At(26, 26).RGBA()
		green = green || g > 0xc000
	}
	apply(frame, "text", map[string]any{"kind": "insert_text", "text": "验收42"}, "applied", marker)
	for !green {
		marker(readLiveHTTPFrame(t, ctx, controller))
	}
	persisted, err := store.BrowserRun(ctx, session.ID, id)
	liveCheck(t, err)
	if persisted.Revision != current.Run.Revision {
		t.Fatalf("unchanged page and media advanced revision: %d -> %d", current.Run.Revision, persisted.Revision)
	}
	slices.Sort(intervals)
	slices.Sort(clicks)
	previousFrame := frame
	liveCheck(t, controller.Close(websocket.StatusNormalClosure, "reconnect"))
	controller = dial(getTicket("control"))
	readLiveReady(t, ctx, controller, "control")
	for frame, _ = readLiveHTTPFrame(t, ctx, controller); !frame.Interactive; {
		frame, _ = readLiveHTTPFrame(t, ctx, controller)
	}
	if frame.ID == previousFrame.ID {
		t.Fatal("reconnected controller received an old input reference")
	}
	if ack := apply(previousFrame, "previous-frame", map[string]any{"kind": "pointer_click", "x": 90, "y": 80}, "rejected", nil); ack.Code != "stale_reference" {
		t.Fatalf("previous control frame was not fenced: %s", ack.Code)
	}
	if ack := apply(frame, "click-A", map[string]any{"kind": "pointer_click", "x": 90, "y": 80}, "rejected", nil); ack.Code != "duplicate_input" {
		t.Fatalf("previous control input was not retained: %s", ack.Code)
	}
	liveCheck(t, controller.Close(websocket.StatusNormalClosure, "focused input"))
	var ticket struct{ Ticket string }
	liveCheck(t, json.Unmarshal(request("POST", base+"/stream-tickets", `{"mode":"control","focusedInput":true}`, api.URL, 201), &ticket))
	controller = dial(ticket.Ticket)
	if !readLiveReady(t, ctx, controller, "control") {
		t.Fatal("focused input was not negotiated")
	}
	for {
		frame, _ = readLiveHTTPFrame(t, ctx, controller)
		if frame.Interactive && slices.ContainsFunc(frame.Editables, func(rect browsercontract.EditableRect) bool {
			return rect.InputMode == "search" && rect.X <= 110 && rect.X+rect.Width > 110 &&
				rect.Y <= 195 && rect.Y+rect.Height > 195
		}) {
			break
		}
	}
	focus := apply(frame, "focused-click", map[string]any{"kind": "pointer_click", "x": 110, "y": 195}, "applied", func(next liveHTTPHeader, _ image.Image) { frame = next }).Focus
	if focus == nil || focus.ID == "" || focus.InputMode != "search" || focus.EnterKeyHint != "search" {
		t.Fatalf("click did not confirm the editable target: %+v", focus)
	}
	colored := func(picture image.Image) bool {
		r, g, b, _ := picture.At(26, 26).RGBA()
		return r > 0xc000 && g > 0xc000 && b < 0x6000
	}
	yellow := false
	awaitColor := func(next liveHTTPHeader, picture image.Image) {
		frame, yellow = next, yellow || colored(picture)
	}
	inserted := apply(frame, "focused-insert", map[string]any{
		"kind": "insert_text", "text": "焦点验收", "focusId": focus.ID,
	}, "applied", awaitColor)
	if inserted.Focus == nil || inserted.Focus.ID != focus.ID {
		t.Fatal("insert did not retain the confirmed focus")
	}
	for {
		kind, packet, err := controller.Read(ctx)
		liveCheck(t, err)
		if kind == websocket.MessageBinary {
			awaitColor(decodeLiveHTTPFrame(t, kind, packet))
			continue
		}
		var event struct {
			Type            string
			Focus           json.RawMessage
			PreviousFocusID string `json:"previousFocusId"`
		}
		liveCheck(t, json.Unmarshal(packet, &event))
		var replacement browsercontract.LiveFocus
		liveCheck(t, json.Unmarshal(event.Focus, &replacement))
		if event.Type != "focus_changed" || event.PreviousFocusID != focus.ID || replacement.ID == "" || replacement.ID == focus.ID || replacement.Bounds == nil || replacement.Bounds.Y != 125 {
			t.Fatalf("focus replacement event = %s", packet)
		}
		break
	}
	if !yellow {
		t.Fatal("confirmed text did not change the real Chromium target")
	}
	stale := apply(frame, "stale-focus-insert", map[string]any{
		"kind": "insert_text", "text": "不得落入", "focusId": focus.ID,
	}, "rejected", nil)
	if stale.Code != "stale_focus" || stale.Focus != nil {
		t.Fatalf("stale focus edit = %+v", stale)
	}
	if _, picture := readLiveHTTPFrame(t, ctx, controller); !colored(picture) {
		t.Fatal("editing with a stale focus reached a page field")
	}
	liveCheck(t, observer.CloseNow())
	liveCheck(t, controller.Close(websocket.StatusNormalClosure, "done"))
	reopened := dial(getTicket("observe"))
	readLiveReady(t, ctx, reopened, "observe")
	readLiveHTTPFrame(t, ctx, reopened)
	liveCheck(t, reopened.CloseNow())
	t.Logf("real HTTP/WS + Chrome + SQLite: cold observe first frame %s, control first frame %s, frame interval p95 %s, click to visible marker p95 %s (30 samples each), reopen, exact Chinese and unchanged revision %d",
		observeLatency.Round(time.Millisecond), firstLatency.Round(time.Millisecond), intervals[28].Round(time.Millisecond),
		clicks[28].Round(time.Millisecond), persisted.Revision)
}

type liveHTTPHeader struct {
	Width       int                            `json:"width"`
	Height      int                            `json:"height"`
	Version     int                            `json:"version"`
	Sequence    uint64                         `json:"seq"`
	ID          string                         `json:"frameId"`
	Tab         string                         `json:"tabId"`
	Revision    int64                          `json:"revision"`
	Interactive bool                           `json:"interactive"`
	Editables   []browsercontract.EditableRect `json:"editables"`
}

func readLiveReady(t *testing.T, ctx context.Context, conn *websocket.Conn, mode string) bool {
	t.Helper()
	kind, message, err := conn.Read(ctx)
	liveCheck(t, err)
	var ready struct {
		Type, Mode   string
		FocusedInput bool
	}
	liveCheck(t, json.Unmarshal(message, &ready))
	if kind != websocket.MessageText || ready.Type != "ready" || ready.Mode != mode {
		t.Fatalf("unexpected ready: %+v", ready)
	}
	return ready.FocusedInput
}

func readLiveHTTPFrame(t *testing.T, ctx context.Context, conn *websocket.Conn) (liveHTTPHeader, image.Image) {
	t.Helper()
	conn.SetReadLimit(3 << 20)
	for {
		kind, packet, err := conn.Read(ctx)
		liveCheck(t, err)
		if kind == websocket.MessageText {
			var event struct{ Type string }
			liveCheck(t, json.Unmarshal(packet, &event))
			if event.Type == "focus_changed" {
				continue
			}
		}
		return decodeLiveHTTPFrame(t, kind, packet)
	}
}

func decodeLiveHTTPFrame(t *testing.T, kind websocket.MessageType, packet []byte) (liveHTTPHeader, image.Image) {
	t.Helper()
	if kind != websocket.MessageBinary || len(packet) < 4 {
		t.Fatalf("expected a binary frame, got %q (%d bytes)", kind, len(packet))
	}
	end := int(binary.BigEndian.Uint32(packet)) + 4
	if end >= len(packet) {
		t.Fatal("frame metadata length exceeds packet")
	}
	var header liveHTTPHeader
	liveCheck(t, json.Unmarshal(packet[4:end], &header))
	if header.Version != 1 || header.Sequence == 0 || header.ID == "" || header.Tab == "" {
		t.Fatalf("unexpected metadata: %+v", header)
	}
	picture, err := jpeg.Decode(bytes.NewReader(packet[end:]))
	liveCheck(t, err)
	return header, picture
}

func liveCheck(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
