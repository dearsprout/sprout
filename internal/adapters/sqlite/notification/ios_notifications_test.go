package notification_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/notifications"
	notificationsdata "github.com/dearsprout/sprout/internal/features/notifications/contract"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

type notificationProviderFunc func(context.Context, notificationsdata.Request) notificationsdata.Outcome

func (f notificationProviderFunc) Send(ctx context.Context, r notificationsdata.Request) notificationsdata.Outcome {
	return f(ctx, r)
}

func TestIOSNotificationOutbox(t *testing.T) {
	s, ctx := sqltest.Database(t)
	handler := server.New(s, server.Config{Notifications: true})
	const (
		phone       = "d6d60d66-9253-4748-b3d7-39e7f0bfedb0"
		other       = "384f635c-305b-4a66-b142-7fdd6ab3dc93"
		deviceToken = "616c61726d"
		rotated     = "726f74617465642d746f6b656e"
		replyText   = "请查看[更新](https://private.example)<think>秘密</think>"
		phoneTag    = "b310723a3a278373c40603525623bbcb"
	)
	installToken := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{146}, 32))
	otherToken := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{147}, 32))
	request := func(method, id, suffix, credential, body string, status int) []byte {
		t.Helper()
		r := httptest.NewRequestWithContext(ctx, method, "http://localhost/api/v1/ios/installations/"+id+suffix, strings.NewReader(body))
		if credential != "" {
			r.Header.Set("X-Sprout-Installation-Token", credential)
		}
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s status=%d expected=%d body=%s", method, suffix, w.Code, status, w.Body.String())
		}
		for _, secret := range []string{installToken, otherToken, deviceToken, rotated} {
			if strings.Contains(w.Body.String(), secret) {
				t.Fatal("installation or APNs token appeared in HTTP")
			}
		}
		return w.Body.Bytes()
	}
	request("PUT", phone, "", installToken, `{"alarmKitAuthorization":"denied"}`, 200)
	request("PUT", other, "", otherToken, `{"alarmKitAuthorization":"authorized"}`, 200)
	request("GET", phone, "/notifications", otherToken, "", 401)
	request("GET", phone, "/notifications", "", "", 401)
	if got := string(request("GET", phone, "/notifications", installToken, "", 200)); !strings.Contains(got, `"providerConfigured":true`) ||
		!strings.Contains(got, `"enabled":false`) {
		t.Fatalf("initial settings %s", got)
	}
	request("PATCH", phone, "/notifications", installToken, `{"deviceToken":"odd"}`, 400)
	request("PATCH", phone, "/notifications", installToken, fmt.Sprintf(`{"enabled":true,"authorization":"authorized","deviceToken":%q}`, deviceToken), 200)
	request("PATCH", other, "/notifications", otherToken, `{"enabled":true,"authorization":"denied","deviceToken":"001122"}`, 200)
	request("PATCH", other, "/notifications", otherToken, fmt.Sprintf(`{"deviceToken":%q}`, deviceToken), 409)

	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "private session"})
	sqltest.Require(t, err)
	appendReply := func(text string) string {
		t.Helper()
		input, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "Get a private update"})
		sqltest.Require(t, err)
		work, err := s.Claim(ctx, "notifications-test", time.Minute)
		sqltest.Require(t, err)
		if work.ID != input.ID {
			t.Fatalf("unexpected work %s", work.ID)
		}
		if text == replyText {
			sqltest.Require(t, s.FinishWithQuickReplies(ctx, work, text, []chatdata.QuickReplyOption{
				{ID: "continue", Text: "Continue"}, {ID: "pause", Text: "Pause"},
			}))
		} else {
			sqltest.Require(t, s.Finish(ctx, work, text, ""))
		}
		history, err := s.Messages(ctx, session.ID, 100)
		sqltest.Require(t, err)
		return history[len(history)-1].ID
	}
	var attempts []notificationsdata.Request
	d := notifications.Dispatcher{Store: s, Provider: notificationProviderFunc(func(_ context.Context, r notificationsdata.Request) notificationsdata.Outcome {
		attempts = append(attempts, r)
		if r.InstallationTag != phoneTag {
			t.Fatal("queued notification did not use the destination installation tag")
		}
		if r.Alert.Title != "private session" || r.Alert.Body != "请查看更新" {
			t.Fatal("unexpected chat notification preview")
		}
		for _, secret := range []string{"private.example", "秘密", session.ID, phone, string(r.Token), deviceToken} {
			if bytes.Contains(r.APNSPayload(), []byte(secret)) {
				t.Fatal("private value appeared in the provider payload")
			}
		}
		if len(attempts) == 1 {
			return notificationsdata.Outcome{Kind: notificationsdata.Retry}
		}
		return notificationsdata.Outcome{Kind: notificationsdata.Accepted}
	})}
	now := func() time.Time { return time.Now().Add(3 * time.Second) }
	dispatch := func(at time.Time, expected bool) {
		t.Helper()
		found, err := d.DispatchOne(ctx, at)
		sqltest.Require(t, err)
		if found != expected {
			t.Fatalf("dispatch found %t expected %t", found, expected)
		}
	}
	message := appendReply(replyText)
	// An independent completion consumer may see the same visible message.
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		return transaction.EnqueueIOSNotifications(ctx, tx, session.ID, message)
	}))
	base := now()
	dispatch(base, true)
	dispatch(base, false)
	dispatch(base.Add(3*time.Second), true)
	dispatch(base.Add(3*time.Second), false)
	if len(attempts) != 2 || attempts[0].ID != attempts[1].ID || string(attempts[1].Token) != "alarm" {
		t.Fatalf("retry did not reuse one stable ID after the transient provider failure")
	}
	targetPath := "/notifications/" + attempts[0].ID
	var target notificationsdata.Target
	sqltest.Require(t, json.Unmarshal(request("GET", phone, targetPath, installToken, "", 200), &target))
	if target.SessionID != session.ID || target.MessageID != message {
		t.Fatalf("click target=%+v", target)
	}
	request("GET", other, targetPath, otherToken, "", 404)
	for _, item := range []struct {
		id, token string
		code      int
	}{{phone, installToken, 200}, {other, otherToken, 404}, {phone, otherToken, 401}, {"", installToken, 401}} {
		req := httptest.NewRequestWithContext(ctx, "GET", "http://localhost/api/v1/ios/notifications/"+attempts[0].ID+"/target", nil)
		if item.id != "" {
			req.Header.Set("X-Sprout-Installation-Id", item.id)
		}
		req.Header.Set("X-Sprout-Installation-Token", item.token)
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		if out.Code != item.code {
			t.Fatalf("target route: %d want %d", out.Code, item.code)
		}
	}

	var status string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT status FROM ios_notifications WHERE notification_id=?1", attempts[0].ID).Scan(&status))
	if status != "submitted" {
		t.Fatalf("provider acceptance state=%q", status)
	}

	sqltest.Require(t, s.SetSettings(ctx, session.ID, workdata.Settings{Followups: false}))
	appendReply("Normal chat should remain notifiable when followups are off.")
	leaseStart := now()
	firstLease, found, err := s.ClaimNotification(ctx, leaseStart)
	sqltest.Require(t, err)
	if !found {
		t.Fatal("reply while followups were off was not queued")
	}
	later := leaseStart.Add(21 * time.Second)
	recovered, found, err := s.ClaimNotification(ctx, later)
	sqltest.Require(t, err)
	if !found || recovered.ID != firstLease.ID || recovered.Attempt != firstLease.Attempt+1 {
		t.Fatalf("recovered push lease=%+v", recovered)
	}
	sqltest.Require(t, s.CompleteNotification(ctx, firstLease, 0, notificationsdata.Outcome{Kind: notificationsdata.Accepted}, later))
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT status FROM ios_notifications WHERE notification_id=?1", recovered.ID).Scan(&status))
	if status != "sending" {
		t.Fatal("obsolete worker result overwrote the recovered attempt")
	}
	sqltest.Require(t, s.CompleteNotification(ctx, recovered, 0, notificationsdata.Outcome{Kind: notificationsdata.Accepted}, later))
	sqltest.Require(t, s.SetSettings(ctx, session.ID, workdata.Settings{Followups: true}))

	appendReply("Do not replay this notification when the foreground closes.")
	request("PUT", phone, "/notifications/presence", installToken, `{"foreground":true}`, 204)
	dispatch(now(), false)
	appendReply("Foreground suppresses new notifications as well.")
	request("PUT", phone, "/notifications/presence", installToken, `{"foreground":false}`, 204)
	dispatch(now(), false)
	request("PATCH", phone, "/notifications", installToken, `{"enabled":false}`, 200)
	appendReply("Disabling app notifications suppresses delivery.")
	request("PATCH", phone, "/notifications", installToken, `{"enabled":true,"authorization":"denied"}`, 200)
	appendReply("System permissions are separate from the preference.")
	dispatch(now(), false)
	request("PATCH", phone, "/notifications", installToken, `{"authorization":"authorized"}`, 200)

	reopened, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer reopened.Close()
	revivalCalls := 0
	resumedDispatcher := notifications.Dispatcher{Store: reopened, Provider: notificationProviderFunc(func(context.Context, notificationsdata.Request) notificationsdata.Outcome {
		revivalCalls++
		return notificationsdata.Outcome{Kind: notificationsdata.Accepted}
	})}
	claim := func() (notificationsdata.Delivery, time.Time) {
		t.Helper()
		at := now()
		row, found, err := s.ClaimNotification(ctx, at)
		sqltest.Require(t, err)
		if !found {
			t.Fatal("fixture notification was not queued")
		}
		return row, at
	}
	togglePreference := func() {
		request("PATCH", phone, "/notifications", installToken, `{"enabled":false}`, 200)
		request("PATCH", phone, "/notifications", installToken, `{"enabled":true}`, 200)
	}
	for _, scenario := range []struct {
		name   string
		change func()
	}{
		{"preference", togglePreference},
		{"foreground", func() {
			request("PUT", phone, "/notifications/presence", installToken, `{"foreground":true}`, 204)
			request("PUT", phone, "/notifications/presence", installToken, `{"foreground":false}`, 204)
		}},
	} {
		appendReply("The claimed notification has not reached the provider.")
		row, at := claim()
		scenario.change()
		found, err := resumedDispatcher.DispatchOne(ctx, at.Add(21*time.Second))
		sqltest.Require(t, err)
		if found || revivalCalls != 0 {
			t.Fatalf("an abandoned lease was resent after %s changed and resumed", scenario.name)
		}
		sqltest.Require(t, reopened.Pool.QueryRowContext(ctx, `SELECT status FROM ios_notifications WHERE notification_id=?1`, row.ID).Scan(&status))
		if status != "suppressed" {
			t.Fatalf("expected suppressed notification after %s changed, got %s", scenario.name, status)
		}
	}

	appendReply("The provider has already accepted this notification.")
	acceptedDuringSuppression, at := claim()
	prepared, ready, err := s.PrepareNotification(ctx, acceptedDuringSuppression, at)
	sqltest.Require(t, err)
	if !ready || prepared.Revision == 0 || prepared.Content.Text != "The provider has already accepted this notification." {
		t.Fatal("fixture did not prepare a registered token")
	}
	togglePreference()
	acceptedAt := at.Add(time.Second)
	sqltest.Require(t, s.CompleteNotification(ctx, acceptedDuringSuppression, prepared.Revision, notificationsdata.Outcome{Kind: notificationsdata.Accepted}, acceptedAt))
	var submitted time.Time
	sqltest.Require(t, reopened.Pool.QueryRowContext(ctx, `SELECT status,submitted_at FROM ios_notifications WHERE notification_id=?1`,
		acceptedDuringSuppression.ID).Scan(&status, common.TimeInto(&submitted)))
	if status != "submitted" || !submitted.Equal(acceptedAt) {
		t.Fatal("a known provider acceptance was lost when preferences changed")
	}

	appendReply("An in-flight error must not revive a suppressed notification.")
	suppressed, at := claim()
	prepared, ready, err = s.PrepareNotification(ctx, suppressed, at)
	sqltest.Require(t, err)
	if !ready {
		t.Fatal("fixture did not prepare the second notification")
	}
	togglePreference()
	sqltest.Require(t, s.CompleteNotification(ctx, suppressed, prepared.Revision, notificationsdata.Outcome{Kind: notificationsdata.Retry, RetryAt: at.Add(3 * time.Second)}, at))
	sqltest.Require(t, s.CompleteNotification(ctx, suppressed, prepared.Revision, notificationsdata.Outcome{Kind: notificationsdata.InvalidToken}, at))
	found, err = resumedDispatcher.DispatchOne(ctx, at.Add(21*time.Second))
	sqltest.Require(t, err)
	if found || revivalCalls != 0 {
		t.Fatal("a late provider failure resurrected a suppressed attempt")
	}
	if got := string(request("GET", phone, "/notifications", installToken, "", 200)); !strings.Contains(got, `"tokenRegistered":true`) {
		t.Fatal("a suppressed attempt cleared the active token")
	}

	task, err := s.CreateTask(ctx, schedulesdata.Task{ID: recorderr.NewID(), SessionID: session.ID, Text: "a private scheduled result", Due: time.Now().Add(-time.Second)})
	sqltest.Require(t, err)
	sqltest.Require(t, s.Tick(ctx, time.Now()))
	sqltest.Require(t, s.Tick(ctx, time.Now()))
	tasks, err := s.Tasks(ctx, session.ID)
	sqltest.Require(t, err)
	if len(tasks) != 1 || tasks[0].ID != task.ID {
		t.Fatalf("unexpected tasks after tick: %+v", tasks)
	}
	var routeID string
	d.Provider = notificationProviderFunc(func(_ context.Context, r notificationsdata.Request) notificationsdata.Outcome {
		if r.InstallationTag != phoneTag {
			t.Error("rotating the APNs token changed the installation tag")
		}
		if routeID == "" {
			routeID = r.ID
			request("PATCH", phone, "/notifications", installToken, fmt.Sprintf(`{"deviceToken":%q}`, rotated), 200)
			return notificationsdata.Outcome{Kind: notificationsdata.InvalidToken}
		}
		if routeID != r.ID || string(r.Token) != "rotated-token" {
			t.Error("rotated token did not use the original notification identity")
		}
		return notificationsdata.Outcome{Kind: notificationsdata.Accepted}
	})
	base = now()
	dispatch(base, true)
	if got := string(request("GET", phone, "/notifications", installToken, "", 200)); !strings.Contains(got, `"tokenRegistered":true`) {
		t.Fatal("old in-flight failure invalidated the replacement APNs token")
	}
	dispatch(base.Add(8*time.Second), true)
	dispatch(base.Add(8*time.Second), false)
	sqltest.Require(t, json.Unmarshal(request("GET", phone, "/notifications/"+routeID, installToken, "", 200), &target))
	var content string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT body FROM messages WHERE message_id=?1", target.MessageID).Scan(&content))
	if target.SessionID != session.ID || content != "a private scheduled result" {
		t.Fatalf("scheduled result target did not resolve to its conversation message")
	}

	appendReply("An abandoned claim for a token about to be invalidated.")
	peerLease, peerStartedAt := claim()
	appendReply("Invalidate only the exact active token.")
	d.Provider = notificationProviderFunc(func(_ context.Context, _ notificationsdata.Request) notificationsdata.Outcome {
		return notificationsdata.Outcome{Kind: notificationsdata.InvalidToken}
	})
	dispatch(now(), true)
	if got := string(request("GET", phone, "/notifications", installToken, "", 200)); !strings.Contains(got, `"tokenRegistered":false`) {
		t.Fatal("permanent APNs invalidation left the active token registered")
	}
	request("PATCH", phone, "/notifications", installToken, fmt.Sprintf(`{"deviceToken":%q}`, rotated), 200)
	dispatch(peerStartedAt.Add(21*time.Second), false)
	sqltest.Require(t, reopened.Pool.QueryRowContext(ctx, `SELECT status FROM ios_notifications WHERE notification_id=?1`, peerLease.ID).Scan(&status))
	if status != "suppressed" {
		t.Fatal("registering a replacement token revived the abandoned lease for an invalidated token")
	}
	side, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	session = side
	appendReply("A side chat with a pending private push.")
	var sideNotice string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT notification_id FROM ios_notifications WHERE session_id=?1", side.ID).Scan(&sideNotice))
	sqltest.Require(t, s.DeleteSession(ctx, side.ID))
	request("GET", phone, "/notifications/"+sideNotice, installToken, "", 404)
	request("GET", phone, targetPath, installToken, "", 200)
	dispatch(now(), false)
	request("PATCH", phone, "/notifications", installToken, `{"deviceToken":null}`, 200)
	handler = server.New(s, server.Config{})
	if got := string(request("GET", phone, "/notifications", installToken, "", 200)); !strings.Contains(got, `"providerConfigured":false`) ||
		!strings.Contains(got, `"enabled":true`) || !strings.Contains(got, `"tokenRegistered":false`) {
		t.Fatalf("missing provider affected device preference: %s", got)
	}
}
