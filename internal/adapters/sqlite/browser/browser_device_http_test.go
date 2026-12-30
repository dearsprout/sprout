package browser_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/capabilities/browser"
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	"github.com/dearsprout/sprout/internal/capabilities/browser/device"
	alarmsdata "github.com/dearsprout/sprout/internal/features/alarms/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	role "github.com/dearsprout/sprout/internal/features/roles/contract"
	voice "github.com/dearsprout/sprout/internal/features/voice/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestBrowserDeviceRuntimeHTTP(t *testing.T) {
	store, ctx := sqltest.Database(t)
	lifetime, cancel := context.WithCancel(ctx)
	manager := browser.New(lifetime, store, nil)
	defer func() { cancel(); manager.Wait() }()
	app := httptest.NewServer(server.New(store, server.Config{Browser: manager, Models: []string{"fixture"}}))
	defer app.Close()

	session, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	other, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	const installation = "c1049792-2065-447d-a1b0-1bb0e8e3d1c8"
	const origin = "https://reading.example"
	var secret [32]byte
	secret[0] = 24
	_, err = store.RegisterIOSInstallation(ctx, installation, sha256.Sum256(secret[:]), alarmsdata.Authorization("unsupported"))
	sqltest.Require(t, err)
	prefix := "/api/v1/sessions/" + session.ID
	id := recorderr.NewID()
	body := `{"id":"` + id + `","runtime":"device","deviceId":"` + installation + `"}`
	request := func(method, path, body string, want int) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, app.URL+path, strings.NewReader(body))
		sqltest.Require(t, err)
		req.Header.Set("Content-Type", "application/json")
		if strings.HasSuffix(path, "/messages") {
			req.Header.Set("X-Sprout-Installation-Id", strings.ToUpper(installation))
			req.Header.Set("X-Sprout-Installation-Token", base64.RawURLEncoding.EncodeToString(secret[:]))
		}
		resp, err := app.Client().Do(req)
		sqltest.Require(t, err)
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		sqltest.Require(t, err)
		if resp.StatusCode != want {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, resp.StatusCode, want, raw)
		}
		return raw
	}
	request("POST", prefix+"/browser-runs", body, 409)
	if got := string(request("GET", prefix+"/browser-devices", "", 200)); !strings.Contains(got, `"devices":[]`) {
		t.Fatalf("registered but disconnected device was listed: %s", got)
	}
	socketCtx, stop := context.WithTimeout(ctx, 12*time.Second)
	defer stop()
	ws, _, err := websocket.Dial(socketCtx, "ws"+strings.TrimPrefix(app.URL, "http")+
		"/api/v1/ios/installations/"+installation+"/browser-bridge",
		&websocket.DialOptions{
			Subprotocols: []string{"sprout.browser-device.v1"},
			HTTPHeader:   http.Header{"X-Sprout-Installation-Token": {base64.RawURLEncoding.EncodeToString(secret[:])}},
		})
	sqltest.Require(t, err)
	defer ws.CloseNow()
	write := func(message any) {
		t.Helper()
		b, err := json.Marshal(message)
		sqltest.Require(t, err)
		sqltest.Require(t, ws.Write(socketCtx, websocket.MessageText, b))
	}
	read := func(into any) {
		t.Helper()
		kind, b, err := ws.Read(socketCtx)
		sqltest.Require(t, err)
		if kind != websocket.MessageText {
			t.Fatal("expected a text device message")
		}
		sqltest.Require(t, json.Unmarshal(b, into))
	}
	write(map[string]any{"type": "hello", "actions": []string{"observe", "navigate", "click", "type"}})
	var ready struct{ Type, DeviceID string }
	read(&ready)
	if ready.Type != "ready" || ready.DeviceID != installation {
		t.Fatalf("invalid bridge registration: %+v", ready)
	}

	var created browsercontract.Result
	sqltest.Require(t, json.Unmarshal(request("POST", prefix+"/browser-runs", body, 201), &created))
	if created.Run.Runtime != "device" || created.Run.WindowID != id || created.Run.DeviceLease != "awaiting_user" ||
		created.Run.Availability != "online" || created.Run.Controller != browsercontract.User {
		t.Fatalf("wrong initial device run: %+v", created.Run)
	}
	request("POST", prefix+"/browser-runs", body, 200)
	request("GET", "/api/v1/sessions/"+other.ID+"/browser-runs/"+id, "", 404)
	request("GET", prefix+"/browser-runs/"+id+"/preview", "", 409)
	request("POST", prefix+"/browser-runs/"+id+"/stream-tickets", `{"mode":"observe"}`, 409)
	type grantMessage struct {
		Type string `json:"type"`
		device.Scope
		Origin string `json:"origin"`
	}
	write(grantMessage{"grant", device.Scope{SessionID: other.ID, RunID: id, WindowID: id}, origin})
	var failure struct{ Type, Code string }
	read(&failure)
	if failure.Type != "error" || failure.Code != "not_found" {
		t.Fatalf("cross-session native grant accepted: %+v", failure)
	}
	write(grantMessage{"grant", device.Scope{SessionID: session.ID, RunID: id, WindowID: id}, origin})
	var granted struct {
		Type string `json:"type"`
		device.Lease
	}
	read(&granted)
	if granted.Type != "lease" || granted.ID == "" || granted.RunID != id || granted.Origin != origin {
		t.Fatalf("invalid device lease: %+v", granted)
	}
	run, err := manager.Get(ctx, session.ID, id)
	sqltest.Require(t, err)
	if run.Controller != browsercontract.Assistant || run.DeviceLease != "active" {
		t.Fatalf("device lease wasn't visible: %+v", run)
	}

	observe := browsercontract.Action{Kind: "observe", ApprovedOrigin: origin, ExpectedRevision: run.Revision, DispatchID: "read-fixture-page"}
	result := make(chan error, 1)
	go func() {
		page, err := manager.Act(socketCtx, session.ID, id, browsercontract.Assistant, observe)
		if err == nil && (page.Page == nil || page.Page.Text != "测试页面" || strings.Contains(page.Page.URL, "private")) {
			err = errors.New("unexpected or unsanitized device observation")
		}
		result <- err
	}()
	var op struct {
		Type string `json:"type"`
		device.Command
	}
	read(&op)
	if op.Type != "op" || op.LeaseID != granted.ID || op.Revision != 1 || op.ActionID != observe.DispatchID {
		t.Fatalf("device command lost its scope: %+v", op)
	}
	write(struct {
		Type string `json:"type"`
		device.Ack
	}{"ack", device.Ack{
		Scope: op.Scope, LeaseID: op.LeaseID, ActionID: op.ActionID, Revision: op.Revision, Status: device.Applied,
		Snapshot: &device.Snapshot{URL: origin + "/book?private=removed", Title: "Reading", Text: "测试页面"},
	}})
	sqltest.Require(t, <-result)
	write(map[string]string{"type": "revoke", "leaseId": granted.ID})
	var revoked struct{ Type, LeaseID string }
	read(&revoked)
	if revoked.Type != "revoked" || revoked.LeaseID != granted.ID {
		t.Fatalf("invalid revoke result: %+v", revoked)
	}
	run, err = manager.Get(ctx, session.ID, id)
	sqltest.Require(t, err)
	if run.Controller != browsercontract.User || run.DeviceLease != "awaiting_user" {
		t.Fatalf("device lease still held by assistant: %+v", run)
	}
	observe.ExpectedRevision = run.Revision
	_, err = manager.Act(ctx, session.ID, id, browsercontract.Assistant, observe)
	if !errors.Is(err, browsercontract.ErrControl) {
		t.Fatalf("revoked lease dispatched another command: %v", err)
	}
	// A direct chat and a voice handoff use the installation validated by the
	// transport. The model neither supplies nor receives the device ID.
	main, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	path := "/api/v1/sessions/" + main.ID
	registry := tools.New(store, nil, nil, nil, manager, nil)
	var windows []string
	for _, spoken := range []bool{false, true} {
		workID := recorderr.NewID()
		if spoken {
			session := voice.Session{SessionID: main.ID, CallID: recorderr.NewID(), InstallationID: installation}
			sqltest.Require(t, store.BeginVoiceTranscript(ctx, session, voice.Context{}))
			sqltest.Require(t, store.ApplyVoiceTranscript(ctx, session, voice.Event{Type: "user.final", ItemID: "u", Text: "在手机里打开网页"}))
			workID, err = store.SubmitVoiceTask(ctx, session, "open", "u", "在手机里打开网页")
			sqltest.Require(t, err)
		} else {
			request("POST", path+"/messages", `{"id":"`+workID+`","text":"在手机里打开网页"}`, 202)
		}
		work := sqltest.ClaimDelegationFixture(t, store, ctx, workID)
		if work.InstallationID != ready.DeviceID || (work.VoiceCallID != "") != spoken {
			t.Fatal("wrong sending device or voice handoff")
		}
		call := tool.Call{ToolCall: llm.ToolCall{ID: "open", Name: "browser.manage_windows", Arguments: `{"action":"open","runtime":"device","url":"https://reading.example/first?view=all"}`}, Step: 1}
		action, needed, err := registry.ApprovalFor(ctx, work, 1, call)
		if err != nil || !needed || !action.Navigation || action.Origin != origin || action.WindowID == "" {
			t.Fatal(action, needed, err)
		}
		if !spoken {
			action.Arguments = call.Arguments
			decision, err := sqltest.Authorize(ctx, store, work, action)
			sqltest.Require(t, err)
			if decision != p.AskUser {
				t.Fatal(decision)
			}
			pending, err := store.Approvals(ctx, main.ID, "", 10)
			sqltest.Require(t, err)
			if len(pending.Pending) != 1 {
				t.Fatalf("expected one website approval, got %d", len(pending.Pending))
			}
			review := pending.Pending[0]
			_, err = store.DecideApproval(ctx, review.ID, p.Decision{SessionID: main.ID, Revision: review.Revision, Decision: p.AllowOnce})
			sqltest.Require(t, err)
			work = sqltest.ClaimDelegationFixture(t, store, ctx, workID)
			decision, err = sqltest.Authorize(ctx, store, work, action)
			sqltest.Require(t, err)
			if decision != p.Allow {
				t.Fatal(decision)
			}
		}
		if result := sqltest.InvokeAuthorized(registry, ctx, work, call, action); result.Outcome != toolresult.ToolCompleted || strings.Contains(result.Content, installation) || strings.Contains(result.Content, "reading.example") {
			t.Fatalf("device dispatch: %+v", result)
		}
		messages, err := store.Messages(ctx, main.ID, 20)
		sqltest.Require(t, err)
		if len(messages) == 0 {
			t.Fatal("missing device card")
		}
		card := messages[len(messages)-1]
		if !card.BrowserCard() || card.Cards[0].ID != action.WindowID || card.Cards[0].URL != origin {
			t.Fatalf("no chat card: %+v", card)
		}
		var window browsercontract.Snapshot
		sqltest.Require(t, json.Unmarshal(request("GET", path+"/browser-runs/"+card.Cards[0].ID, "", 200), &window))
		if window.Runtime != "device" || window.DeviceID != ready.DeviceID || window.WindowID != action.WindowID || window.WorkID != workID || window.Provider != "ios_webview" || window.URL != origin+"/first" || window.OpeningURL != origin+"/first?view=all" || window.Availability != "online" || window.Controller != browsercontract.User || window.DeviceLease != "awaiting_user" {
			t.Fatalf("wrong device window: %+v", window)
		}
		windows = append(windows, window.ID)
		sqltest.Require(t, store.Finish(ctx, work, "请点开窗口。", ""))
	}

	t.Run("later chat uses the same device window", func(t *testing.T) {
		turn, err := store.Submit(ctx, workdata.Submission{SessionID: main.ID, Text: "能看到我做了什么吗？"})
		sqltest.Require(t, err)
		work := sqltest.ClaimDelegationFixture(t, store, ctx, turn.ID)
		list := func(lease string) {
			t.Helper()
			got := sqltest.Invoke(registry, ctx, work, tool.Call{ToolCall: llm.ToolCall{Name: "browser.manage_windows", ID: "list", Arguments: `{"action":"list"}`}})
			if !strings.Contains(got, `"device_lease":"`+lease+`"`) || !strings.Contains(got, `"availability":"online"`) ||
				strings.Contains(got, installation) || strings.Contains(got, "reading.example") || strings.Contains(got, "私密") {
				t.Fatal(got)
			}
		}
		list("awaiting_user")
		observe := tool.Call{ToolCall: llm.ToolCall{Name: "browser.use_device", ID: "read", Arguments: `{"action":"observe"}`}, Step: 1}
		if _, _, err := registry.ApprovalFor(ctx, work, 1, observe); err == nil || !strings.Contains(err.Error(), windows[0]) || !strings.Contains(err.Error(), windows[1]) || strings.Contains(err.Error(), "reading.example") {
			t.Fatal("missing or unsafe choices", err)
		}
		// Close the second window. The only remaining window belongs to
		// the completed text turn, which already obtained site approval.
		second, err := manager.Get(ctx, main.ID, windows[1])
		sqltest.Require(t, err)
		_, err = manager.Act(ctx, main.ID, second.ID, browsercontract.User, browsercontract.Action{Kind: "close", Revision: second.Revision})
		sqltest.Require(t, err)
		denied := func() {
			t.Helper()
			if _, _, err := registry.ApprovalFor(ctx, work, 1, observe); err == nil || !strings.Contains(err.Error(), "交给助理") || strings.Contains(err.Error(), "reading.example") {
				t.Fatal("missing handoff instruction", err)
			}
		}
		denied()
		windowID := windows[0]
		write(grantMessage{"grant", device.Scope{SessionID: main.ID, RunID: windowID, WindowID: windowID}, origin})
		read(&granted)
		if granted.Type != "lease" || granted.RunID != windowID {
			t.Fatal(granted)
		}
		list("active")
		run, err := manager.Get(ctx, main.ID, windowID)
		sqltest.Require(t, err)
		a, needed, err := registry.ApprovalFor(ctx, work, 1, observe)
		if err != nil || !needed || !a.Observe || a.WindowID != windowID || a.Origin != origin || a.WindowRevision != run.Revision ||
			run.WorkID == work.ID || run.WorkStatus != "completed" {
			t.Fatal(a, run, err)
		}
		a.Arguments = observe.Arguments
		decision, err := sqltest.Authorize(ctx, store, work, a)
		if err != nil || decision != p.Allow {
			t.Fatal(decision, err)
		}

		dispatch := func(call tool.Call, auth p.Action, revision uint64, args device.Arguments, snapshot *device.Snapshot) string {
			t.Helper()
			done := make(chan role.Result, 1)
			go func() { done <- sqltest.InvokeAuthorized(registry, socketCtx, work, call, auth) }()
			var command struct {
				Type string `json:"type"`
				device.Command
			}
			read(&command)
			expectedID := (role.Invocation{Work: work, Call: call}).EffectID()
			if command.Type != "op" || command.LeaseID != granted.ID || command.Revision != revision || command.ActionID != expectedID ||
				command.Scope != granted.Scope || command.Args != args || !strings.Contains(call.Arguments, `"action":"`+string(command.Kind)+`"`) {
				t.Fatalf("wrong device command: %+v", command)
			}
			write(struct {
				Type string `json:"type"`
				device.Ack
			}{"ack", device.Ack{Scope: command.Scope, LeaseID: granted.ID, ActionID: command.ActionID, Revision: revision, Status: device.Applied, Snapshot: snapshot}})
			result := <-done
			if result.Outcome != toolresult.ToolCompleted || len(result.Images) != 0 || len(result.Content) > tool.DefaultResultLimit ||
				strings.Contains(result.Content, installation) || strings.Contains(result.Content, "private") || strings.Contains(result.Content, "openingUrl") {
				t.Fatalf("unexpected result: %+v", result)
			}
			return result.Content
		}
		page := &device.Snapshot{URL: origin + "/chapter?private=1#private", Title: "私密标题", Text: "私密正文",
			Elements: []device.Element{{Ref: "snapshot:0", Role: "button", Name: "下一章"}}}
		// Check the full device text and element budgets through the wire
		// and the model receipt, including JSON expansion.
		page.Text += strings.Repeat("a", 8192-len(page.Text))
		for i := 1; i < 32; i++ {
			page.Elements = append(page.Elements, device.Element{Ref: "snapshot:" + strconv.Itoa(i), Role: "button", Name: strings.Repeat("&", 256)})
		}
		got := dispatch(observe, a, 1, device.Arguments{}, page)
		var observed browsercontract.Result
		sqltest.Require(t, json.Unmarshal([]byte(got), &observed))
		if observed.Page == nil || observed.Page.Text != page.Text || len(observed.Page.Elements) != 32 ||
			observed.Page.Elements[0].Name != "下一章" || observed.Page.Elements[0].Ref != "snapshot:0" {
			t.Fatal("incomplete device observation")
		}
		list("active")

		click := tool.Call{ToolCall: llm.ToolCall{Name: "browser.use_device", ID: "next", Arguments: `{"action":"click","task_id":"` + windowID + `","ref":"snapshot:0"}`}, Step: 2}
		input, needed, err := registry.ApprovalFor(ctx, work, 2, click)
		if err != nil || !needed || !input.Sensitive || !input.ScreenOnly || input.WindowRevision != a.WindowRevision+1 {
			t.Fatal(input, err)
		}
		input.Arguments = click.Arguments
		decision, err = sqltest.Authorize(ctx, store, work, input)
		if err != nil || decision != p.AskUser {
			t.Fatal("site grant bypassed screen confirmation", decision, err)
		}
		pending, err := store.Approvals(ctx, main.ID, "", 10)
		sqltest.Require(t, err)
		if len(pending.Pending) != 1 || len(pending.Pending[0].AllowedDecisions) != 2 {
			t.Fatal(pending)
		}
		review := pending.Pending[0]
		_, err = store.DecideApproval(ctx, review.ID, p.Decision{SessionID: main.ID, Revision: review.Revision, Decision: p.AllowOnce})
		sqltest.Require(t, err)
		work = sqltest.ClaimDelegationFixture(t, store, ctx, work.ID)
		decision, err = sqltest.Authorize(ctx, store, work, input)
		if err != nil || decision != p.Allow {
			t.Fatal(decision, err)
		}
		dispatch(click, input, 2, device.Arguments{Ref: "snapshot:0"}, nil)
		current, err := manager.Get(ctx, main.ID, windowID)
		if err != nil || current.Revision != input.WindowRevision+1 {
			t.Fatal(current, err)
		}
		if stale := sqltest.InvokeAuthorized(registry, ctx, work, click, input); stale.Outcome == toolresult.ToolCompleted || !strings.Contains(stale.Content, "重新查看") {
			t.Fatal("old revision reused after input", stale)
		}
		write(map[string]string{"type": "revoke", "leaseId": granted.ID})
		read(&revoked)
		if revoked.Type != "revoked" || revoked.LeaseID != granted.ID {
			t.Fatal(revoked)
		}
		list("awaiting_user")
		denied()
		if result := sqltest.InvokeAuthorized(registry, ctx, work, observe, a); result.Outcome != toolresult.ToolNotDispatched || !strings.Contains(result.Content, "交给助理") || strings.Contains(result.Content, "私密") || strings.Contains(result.Content, "reading.example") {
			t.Fatal("revoked dispatch", result)
		}
	})
}
