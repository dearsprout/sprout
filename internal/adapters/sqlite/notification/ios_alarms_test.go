package notification_test

import (
	"bytes"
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
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	alarmsdata "github.com/dearsprout/sprout/internal/features/alarms/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestIOSAlarmDelivery(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "iPhone alarms"})
	sqltest.Require(t, err)
	h := server.New(s, server.Config{Models: []string{"fixture"}})
	const path = "/api/v1/ios/installations/"
	phone, other := "A0B1C2D3-E4F5-4678-9012-ABCDEF123456", "a0b1c2d3-e4f5-4678-9012-abcdef123457"
	const tokenHeader = "X-Sprout-Installation-Token"
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{42}, 32))
	otherToken := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{43}, 32))
	request := func(method, route, body, install, secret string, web bool, code int) []byte {
		t.Helper()
		r := httptest.NewRequestWithContext(ctx, method, "http://localhost"+route, strings.NewReader(body))
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		if install != "" {
			r.Header.Set("X-Sprout-Installation-Id", install)
		}
		if secret != "" {
			r.Header.Set(tokenHeader, secret)
		}
		if web {
			r.Header.Set("Origin", "http://localhost")
			r.Header.Set("Sec-Fetch-Site", "same-origin")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("%s %s status %d; want %d; body: %s", method, route, w.Code, code, w.Body.Bytes())
		}
		if strings.Contains(w.Body.String(), token) || strings.Contains(w.Body.String(), otherToken) {
			t.Fatal("installation route leaked a credential")
		}
		return w.Body.Bytes()
	}
	setAuthorization := func(id, secret, auth string, code int) {
		t.Helper()
		request("PUT", path+id, fmt.Sprintf(`{"alarmKitAuthorization":%q}`, auth), "", secret, false, code)
	}
	setAuthorization(phone, token, "notDetermined", 200)
	setAuthorization(phone, otherToken, "authorized", 401)
	setAuthorization(other, otherToken, "authorized", 200)
	request("GET", path+phone+"/alarms", "", "", otherToken, false, 401)
	request("GET", path+phone+"/alarms", "", "", "", false, 401)
	request("GET", path+phone+"/alarms", "", "", token, true, 403)

	messageRoute := "/api/v1/sessions/" + session.ID + "/messages"
	turnID := recorderr.NewID()
	input := fmt.Sprintf(`{"id":%q,"text":"Please create a ten-minute alarm named Reading"}`, turnID)
	request("POST", messageRoute, input, phone, otherToken, false, 401)
	request("POST", messageRoute, input, phone, token, true, 403)
	request("POST", messageRoute, input, phone, token, false, 202)
	request("POST", messageRoute, input, phone, token, false, 202)
	request("POST", messageRoute, input, "", "", false, 409)
	work, err := s.Claim(ctx, "ios-alarm-test", time.Minute)
	sqltest.Require(t, err)
	if work.ID != turnID || work.InstallationID != strings.ToLower(phone) {
		t.Fatalf("unexpected lease %s on %s", work.ID, work.InstallationID)
	}
	r := toolspkg.New(s, nil, nil, nil, nil, nil)
	bare := work
	bare.InstallationID = ""
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"kind":"timer","title":"Reading","seconds":600}`, ID: "create", Name: "alarm.create"}}
	if got := sqltest.Invoke(r, ctx, bare, call); !strings.Contains(got, "record changed") {
		t.Fatalf("forged unbound tool invocation=%s", got)
	}
	alarmFrom := func(work workdata.Work, call rttool.Call) alarmsdata.Alarm {
		t.Helper()
		var alarm alarmsdata.Alarm
		body := sqltest.Invoke(r, ctx, work, call)
		sqltest.Require(t, json.Unmarshal([]byte(body), &alarm))
		if alarm.ID == "" {
			t.Fatalf("expected alarm result, got %s", body)
		}
		return alarm
	}
	initial := alarmFrom(work, call)
	if initial.State != alarmsdata.Submitted || initial.Revision != 1 || !alarmsdata.ValidID(initial.ID) || !alarmsdata.ValidID(initial.CommandID) {
		t.Fatalf("initial alarm=%+v", initial)
	}
	if replay := alarmFrom(work, call); replay.CommandID != initial.CommandID || replay.ID != initial.ID {
		t.Fatalf("create replay=%+v", replay)
	}
	if got := sqltest.Invoke(r, ctx, work, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"kind":"timer","title":"Something else","seconds":50}`, ID: "create", Name: "alarm.create"}}); !strings.Contains(got, "record changed") {
		t.Fatalf("changed idempotent input=%s", got)
	}
	commandsPath := path + phone + "/alarm-commands"
	getCommands := func() []alarmsdata.Command {
		t.Helper()
		var commands []alarmsdata.Command
		sqltest.Require(t, json.Unmarshal(request("GET", commandsPath, "", "", token, false, 200), &commands))
		return commands
	}
	var commands = getCommands()
	if len(commands) != 1 || commands[0].AlarmID != initial.ID || commands[0].Schedule.Seconds != 600 {
		t.Fatalf("device delivery=%+v", commands)
	}
	if replay := getCommands(); len(replay) != 1 || replay[0].ID != commands[0].ID {
		t.Fatalf("pending command disappeared or changed during fetch: %+v", replay)
	}
	request("PUT", path+other+"/alarm-commands/"+initial.CommandID+"/receipt", `{"revision":1,"state":"received"}`, "", otherToken, false, 404)
	receipt := func(a alarmsdata.Alarm, st alarmsdata.State, fire time.Time, code int) alarmsdata.Command {
		t.Helper()
		body, err := json.Marshal(alarmsdata.Receipt{Revision: a.Revision, State: st, ExpectedFireAt: fire})
		sqltest.Require(t, err)
		raw := request("PUT", commandsPath+"/"+a.CommandID+"/receipt", string(body), "", token, false, code)
		var result alarmsdata.Command
		if code == 200 {
			sqltest.Require(t, json.Unmarshal(raw, &result))
		}
		return result
	}
	fire := time.Now().Add(10 * time.Minute)
	receipt(initial, alarmsdata.Scheduled, fire, 409)
	receipt(initial, alarmsdata.Received, time.Time{}, 200)
	receipt(initial, alarmsdata.AwaitingAuthorization, time.Time{}, 200)
	if observed := alarmFrom(work, call); observed.State != alarmsdata.AwaitingAuthorization {
		t.Fatalf("authorization wait lost: %+v", observed)
	}
	_, err = s.Pool.ExecContext(ctx, "UPDATE alarm_commands SET expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE command_id=?1", initial.CommandID)
	sqltest.Require(t, err)
	if observe := getCommands(); len(observe) != 1 || observe[0].State != alarmsdata.Unknown || !observe[0].ReconcileOnly {
		t.Fatalf("reconnect reconciliation=%+v", observe)
	}
	setAuthorization(phone, token, "authorized", 200)
	receipt(initial, alarmsdata.Scheduled, fire, 200)
	if replay := receipt(initial, alarmsdata.Scheduled, fire, 200); replay.State != alarmsdata.Scheduled {
		t.Fatalf("scheduled replay=%+v", replay)
	}
	if ack := receipt(initial, alarmsdata.Received, time.Time{}, 200); ack.State != alarmsdata.Scheduled {
		t.Fatalf("late acknowledgement overrode result: %+v", ack)
	}
	getAlarms := func() []alarmsdata.Alarm {
		t.Helper()
		var listed []alarmsdata.Alarm
		sqltest.Require(t, json.Unmarshal(request("GET", path+phone+"/alarms", "", "", token, false, 200), &listed))
		return listed
	}
	listed := getAlarms()
	if len(listed) != 1 || listed[0].State != alarmsdata.Scheduled || listed[0].NeedsVerification {
		t.Fatalf("device-scheduled list=%+v", listed)
	}
	pastFire := time.Now().Add(-time.Second).UTC().Truncate(time.Microsecond)
	_, err = s.Pool.ExecContext(ctx, "UPDATE alarm_commands SET expected_fire_at=?2 WHERE command_id=?1", initial.CommandID, common.TimeBind(pastFire))
	sqltest.Require(t, err)
	if elapsed := alarmFrom(work, call); elapsed.State != alarmsdata.Scheduled || !elapsed.NeedsVerification {
		t.Fatalf("elapsed alarm claimed ringing or certainty: %+v", elapsed)
	}
	setAuthorization(phone, token, "denied", 200)
	cancel := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"title":"Reading"}`, ID: "cancel", Name: "alarm.cancel"}}
	cancelling := alarmFrom(work, cancel)
	if cancelling.ID != initial.ID || cancelling.Revision != 2 || cancelling.Action != alarmsdata.Cancel || cancelling.State != alarmsdata.Submitted {
		t.Fatalf("cancellation=%+v", cancelling)
	}
	listed = getAlarms()
	if len(listed) != 1 || listed[0].State != alarmsdata.Submitted || !listed[0].NeedsVerification ||
		listed[0].LastConfirmed == nil || listed[0].LastConfirmed.State != alarmsdata.Scheduled ||
		listed[0].LastConfirmed.Revision != 1 || !listed[0].LastConfirmed.ExpectedFireAt.Equal(pastFire) {
		t.Fatalf("pending cancel hid the last device-confirmed schedule: %+v", listed)
	}
	ageCancellation := func(a alarmsdata.Alarm) {
		t.Helper()
		_, err := s.Pool.ExecContext(ctx, `UPDATE alarm_commands
			SET expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-6 minutes') || '000000+00:00'),updated_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-11 minutes') || '000000+00:00')
			WHERE command_id=?1`, a.CommandID)
		sqltest.Require(t, err)
	}
	assertClaimableCancellation := func(a alarmsdata.Alarm) {
		t.Helper()
		commands := getCommands()
		if len(commands) != 1 || commands[0].ID != a.CommandID || commands[0].AlarmID != a.ID ||
			commands[0].Revision != a.Revision || commands[0].Action != alarmsdata.Cancel ||
			commands[0].State != alarmsdata.Unknown || commands[0].ReconcileOnly ||
			commands[0].ExpiresAt.Before(time.Now().Add(4*time.Minute)) {
			t.Fatalf("cancellation cannot be executed on reconnect: %+v", commands)
		}
	}
	ageCancellation(cancelling)
	assertClaimableCancellation(cancelling)
	receipt(initial, alarmsdata.Scheduled, fire, 409)
	cancel.ID = "more-cancel"
	if n := alarmFrom(work, cancel); n.CommandID != cancelling.CommandID || n.Revision != 2 {
		t.Fatalf("pending cancellation duplicated: %+v", n)
	}
	receipt(cancelling, alarmsdata.Received, time.Time{}, 200)
	if expired := receipt(cancelling, alarmsdata.Expired, time.Time{}, 200); expired.State != alarmsdata.Unknown {
		t.Fatalf("a local execution timeout withdrew the cancellation: %+v", expired)
	}
	assertClaimableCancellation(cancelling)
	receipt(cancelling, alarmsdata.Cancelled, time.Time{}, 200)
	cancelled := alarmFrom(work, cancel)
	if cancelled.State != alarmsdata.Cancelled || cancelled.CommandID != cancelling.CommandID || len(getCommands()) != 0 ||
		cancelled.NeedsVerification || cancelled.LastConfirmed == nil || cancelled.LastConfirmed.State != alarmsdata.Cancelled {
		t.Fatalf("cancel result=%+v", cancelled)
	}
	if repeated := alarmFrom(work, rttool.Call{ToolCall: llm.ToolCall{Arguments: fmt.Sprintf(`{"alarm_id":%q}`, cancelled.ID), ID: "already-cancelled", Name: "alarm.cancel"}}); repeated.CommandID != cancelled.CommandID {
		t.Fatalf("a confirmed cancellation was duplicated: %+v", repeated)
	}

	setAuthorization(phone, token, "authorized", 200)
	call.ID, call.Arguments = "restart-alarm", `{"kind":"timer","title":"Restart","seconds":600}`
	restartAlarm := alarmFrom(work, call)
	receipt(restartAlarm, alarmsdata.Received, time.Time{}, 200)
	receipt(restartAlarm, alarmsdata.Scheduled, fire, 200)
	setAuthorization(phone, token, "unsupported", 200)
	restartCancel := rttool.Call{ToolCall: llm.ToolCall{Arguments: fmt.Sprintf(`{"alarm_id":%q}`, restartAlarm.ID), ID: "restart-cancel", Name: "alarm.cancel"}}
	restart := alarmFrom(work, restartCancel)
	if restart.State != alarmsdata.Submitted {
		t.Fatalf("registered availability prevented handing off the cancellation: %+v", restart)
	}
	receipt(restart, alarmsdata.Received, time.Time{}, 200)
	ageCancellation(restart)
	s.Close()
	s, err = sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	t.Cleanup(s.Close)
	h = server.New(s, server.Config{Models: []string{"fixture"}})
	r = toolspkg.New(s, nil, nil, nil, nil, nil)
	assertClaimableCancellation(restart)
	receipt(restartAlarm, alarmsdata.Scheduled, fire, 409)
	receipt(restart, alarmsdata.Denied, time.Time{}, 200)
	explicitFailure := alarmFrom(work, restartCancel)
	if explicitFailure.State != alarmsdata.Denied || !explicitFailure.NeedsVerification || explicitFailure.LastConfirmed == nil ||
		explicitFailure.LastConfirmed.State != alarmsdata.Scheduled || explicitFailure.CommandID != restart.CommandID || len(getCommands()) != 0 {
		t.Fatalf("device refusal hid the schedule or retried without user action: %+v", explicitFailure)
	}
	setAuthorization(phone, token, "authorized", 200)
	restartCancel.ID = "retry-after-real-denial"
	retry := alarmFrom(work, restartCancel)
	if retry.ID != restart.ID || retry.Revision != restart.Revision+1 || retry.CommandID == restart.CommandID {
		t.Fatalf("explicit retry after denial did not advance the same alarm: %+v", retry)
	}
	receipt(restart, alarmsdata.Cancelled, time.Time{}, 409)
	receipt(retry, alarmsdata.Received, time.Time{}, 200)
	receipt(retry, alarmsdata.Cancelled, time.Time{}, 200)

	call.ID = "offline"
	call.Arguments = fmt.Sprintf(`{"kind":"once","title":"Offline","fire_at":%q}`, time.Now().Add(time.Hour).Format(time.RFC3339))
	offline := alarmFrom(work, call)
	_, err = s.Pool.ExecContext(ctx, "UPDATE alarm_commands SET expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '-1 second') || '000000+00:00') WHERE command_id=?1", offline.CommandID)
	sqltest.Require(t, err)
	if expired := alarmFrom(work, call); expired.State != alarmsdata.Expired || len(getCommands()) != 0 {
		t.Fatalf("expired offline alarm was dispatched: %+v", expired)
	}
	receipt(offline, alarmsdata.Received, time.Time{}, 409)

	call.ID = "weekly"
	call.Arguments = `{"kind":"weekly","title":"Weekly","hour":0,"minute":30,"weekdays":[1,7]}`
	weekly := alarmFrom(work, call)
	receipt(weekly, alarmsdata.Received, time.Time{}, 200)
	receipt(weekly, alarmsdata.Denied, time.Time{}, 200)
	if denied := alarmFrom(work, call); denied.State != alarmsdata.Denied {
		t.Fatalf("OS denial=%+v", denied)
	}
	setAuthorization(phone, token, "unsupported", 200)
	call.ID = "unsupported"
	if unavailable := alarmFrom(work, call); unavailable.State != alarmsdata.Unsupported || len(getCommands()) != 0 {
		t.Fatalf("unsupported device command=%+v", unavailable)
	}
	request("GET", path+other+"/alarms", "", "", otherToken, false, 200)
	sqltest.Require(t, s.FinishWithQuickReplies(ctx, work, "iPhone alarm results recorded.", nil))

	setAuthorization(phone, token, "authorized", 200)
	sideID, firstID := recorderr.NewID(), recorderr.NewID()
	sideRoute := "/api/v1/sessions/" + sideID + "/first-message"
	sideInput := fmt.Sprintf(`{"requestId":%q,"text":"Start a side chat timer","mode":"fresh"}`, firstID)
	request("POST", sideRoute, sideInput, phone, otherToken, false, 401)
	var created, repeatedFirst workdata.SessionFirstMessage
	sqltest.Require(t, json.Unmarshal(request("POST", sideRoute, sideInput, phone, token, false, 202), &created))
	sqltest.Require(t, json.Unmarshal(request("POST", sideRoute, sideInput, phone, token, false, 202), &repeatedFirst))
	if created.Session.Kind != chatdata.SessionSideChat || created.Session.ID != sideID || created.Work.ID != firstID ||
		repeatedFirst.Work.ID != firstID || created.Work.InstallationID != "" {
		t.Fatalf("side-chat first send was not idempotently admitted: %+v %+v", created, repeatedFirst)
	}
	request("POST", sideRoute, sideInput, other, otherToken, false, 409)
	request("POST", sideRoute, sideInput, "", "", false, 409)
	request("POST", sideRoute, sideInput, phone, otherToken, false, 401)
	sideWork, err := s.Claim(ctx, "ios-side-alarm-test", time.Minute)
	sqltest.Require(t, err)
	if sideWork.ID != firstID || sideWork.SessionID != sideID || sideWork.InstallationID != strings.ToLower(phone) {
		t.Fatalf("side-chat work did not retain the verified installation: %+v", sideWork)
	}
	sideAlarm := alarmFrom(sideWork, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"kind":"timer","title":"Side","seconds":600}`, ID: "side-alarm", Name: "alarm.create"}})
	mine := getCommands()
	if len(mine) != 1 || mine[0].ID != sideAlarm.CommandID || mine[0].AlarmID != sideAlarm.ID {
		t.Fatalf("own installation cannot retrieve the side-chat alarm: %+v", mine)
	}
	var theirs []alarmsdata.Command
	sqltest.Require(t, json.Unmarshal(request("GET", path+other+"/alarm-commands", "", "", otherToken, false, 200), &theirs))
	if len(theirs) != 0 {
		t.Fatalf("side-chat alarm leaked to another authenticated installation: %+v", theirs)
	}
	receipt(sideAlarm, alarmsdata.Received, time.Time{}, 200)
	receipt(sideAlarm, alarmsdata.Scheduled, fire, 200)
	sqltest.Require(t, s.FinishWithQuickReplies(ctx, sideWork, "Side-chat timer recorded.", nil))
}
