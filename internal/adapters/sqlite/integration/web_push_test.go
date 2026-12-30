package integration_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/notifications"
	notificationsdata "github.com/dearsprout/sprout/internal/features/notifications/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

type pushCapture struct {
	sent   []notificationsdata.Request
	result notificationsdata.OutcomeKind
}

func (c *pushCapture) Send(_ context.Context, r notificationsdata.Request) notificationsdata.Outcome {
	c.sent = append(c.sent, r)
	return notificationsdata.Outcome{Kind: c.result}
}

func webDispatcher(t *testing.T, s *sqlite.Store) (notifications.Dispatcher, *pushCapture) {
	t.Helper()
	_, err := s.Pool.ExecContext(t.Context(), `INSERT INTO web_push_subscriptions(subscription_id,endpoint,subscription_json,is_enabled)
		VALUES('test-browser','https://push.example.org/fixture','{}',1)`)
	sqltest.Require(t, err)
	c := &pushCapture{result: notificationsdata.Accepted}
	return notifications.Dispatcher{Store: sqlite.WebPushOutbox{Store: s}, Provider: c}, c
}

const testPhone = "d6d60d66-9253-4748-b3d7-39e7f0bfedb0"

func iosDispatcher(t *testing.T, s *sqlite.Store) (notifications.Dispatcher, *pushCapture) {
	t.Helper()
	_, err := s.Pool.ExecContext(t.Context(), `INSERT INTO ios_installations(installation_id,token_sha256,alarmkit_authorization) VALUES(?,lower(hex(zeroblob(32))),'denied')`, testPhone)
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(t.Context(), `INSERT INTO ios_notification_settings(installation_id,is_enabled,os_authorization,device_token) VALUES(?,true,'authorized',?)`, testPhone, []byte("fixture-token"))
	sqltest.Require(t, err)
	c := &pushCapture{result: notificationsdata.Accepted}
	return notifications.Dispatcher{Store: s, Provider: c}, c
}

func TestPushCurrentMessageAndRetry(t *testing.T) {
	s, ctx := sqltest.Database(t)
	main, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	side, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Title: "旧标题"})
	sqltest.Require(t, err)
	web, browser := webDispatcher(t, s)
	ios, phone := iosDispatcher(t, s)
	name := "小豆"
	web.AssistantName = func() string { return name }
	ios.AssistantName = web.AssistantName
	appendMessage := func(session, id string) {
		t.Helper()
		sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
			return transaction.AppendNotifiableAssistantMessage(ctx, tx, session, "", "**初稿**<think>秘密</think> [[widget:秘密]] <span hidden>秘密</span>",
				json.RawMessage(`{"reasoning":"秘密","arguments":"秘密","tool_result":"秘密"}`), id, time.Now())
		}))
	}
	appendMessage(main.ID, "first")
	now := time.Now().Add(time.Second)
	dispatch := func(at time.Time, title, body string) {
		t.Helper()
		before := len(browser.sent)
		for _, d := range []notifications.Dispatcher{web, ios} {
			found, err := d.DispatchOne(ctx, at)
			sqltest.Require(t, err)
			if !found {
				t.Fatal("missing queued notification")
			}
		}
		if len(browser.sent) != before+1 || len(phone.sent) != before+1 {
			t.Fatal("missing notification")
		}
		w, p := browser.sent[before], phone.sent[before]
		if w.Alert != (notificationsdata.Alert{Title: title, Body: body}) || p.Alert != w.Alert ||
			w.InstallationTag != "" || p.InstallationTag != notifications.InstallationTag(testPhone) {
			t.Fatal("incorrect notification preview or installation tag")
		}
		for _, payload := range [][]byte{w.WebPushPayload(), p.APNSPayload()} {
			if !json.Valid(payload) || bytes.Contains(payload, []byte("秘密")) || bytes.Contains(payload, []byte(main.ID)) ||
				bytes.Contains(payload, []byte("private.example")) || bytes.Contains(payload, p.Token) {
				t.Fatal("invalid notification or private fields present")
			}
		}
	}
	browser.result, phone.result = notificationsdata.Retry, notificationsdata.Retry
	dispatch(now, "小豆", "初稿")
	name = "小芽"
	_, err = s.Pool.ExecContext(ctx, `UPDATE messages SET body='[定稿](https://private.example)' WHERE message_id='first'`)
	sqltest.Require(t, err)
	browser.result, phone.result = notificationsdata.Accepted, notificationsdata.Accepted
	dispatch(now.Add(3*time.Second), "小芽", "定稿")
	if browser.sent[0].ID != browser.sent[1].ID || phone.sent[0].ID != phone.sent[1].ID {
		t.Fatal("retry changed notification ID")
	}
	appendMessage(side.ID, "second")
	_, err = s.Pool.ExecContext(ctx, `UPDATE session_settings SET title='周末旅行' WHERE session_id=?`, side.ID)
	sqltest.Require(t, err)
	dispatch(now.Add(4*time.Second), "周末旅行", "初稿")
	target, err := s.WebPushTarget(ctx, "test-browser", browser.sent[2].ID)
	sqltest.Require(t, err)
	if target.SessionID != side.ID || target.MessageID != "second" || target.TargetKind != "session" {
		t.Fatal(target)
	}
}

func TestPushRechecksVisibilityAndContentType(t *testing.T) {
	for _, tc := range []struct{ name, change, body string }{
		{"deleted", `UPDATE messages SET deleted_at=utc_now() WHERE event_seq IN (SELECT event_seq FROM web_push_deliveries)`, ""},
		{"expired", `UPDATE ios_notifications SET expires_at=utc_now(); UPDATE web_push_deliveries SET expires_at=utc_now()`, ""},
		{"not ready", `UPDATE chat_events SET is_display_text_ready=0 WHERE message_id='reply'`, ""},
		{"hidden", `UPDATE chat_events SET visibility='hidden' WHERE message_id='reply'`, ""},
		{"private work", `UPDATE chat_events SET transcript_surface='subagent' WHERE message_id='reply'`, ""},
		{"tool", `UPDATE chat_events SET kind='tool_output' WHERE message_id='reply'`, ""},
		{"retired", `UPDATE sessions SET deleted_at=utc_now()`, ""},
		{"archived", `UPDATE sessions SET archived_at=utc_now()`, ""},
		{"app", `INSERT INTO message_parts(session_id,event_seq,cards_json) SELECT session_id,event_seq,'[{"kind":"app","title":"秘密","url":"秘密"}]' FROM web_push_deliveries`, "发来一个应用"},
		{"image", `INSERT INTO artifacts(session_id,artifact_id,path,media_type,content_bytes,content_sha256,thumbnail)
			SELECT session_id,'picture','秘密','image/png',1,lower(hex(zeroblob(32))),x'00' FROM web_push_deliveries;
			INSERT INTO message_artifacts SELECT session_id,event_seq,'picture',1 FROM web_push_deliveries`, "发来一张图片"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			side, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "出行"})
			sqltest.Require(t, err)
			web, browser := webDispatcher(t, s)
			ios, phone := iosDispatcher(t, s)
			sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
				return transaction.AppendNotifiableAssistantMessage(ctx, tx, side.ID, "", "", nil, "reply", time.Now())
			}))
			_, err = s.Pool.ExecContext(ctx, tc.change)
			sqltest.Require(t, err)
			for _, d := range []notifications.Dispatcher{web, ios} {
				found, err := d.DispatchOne(ctx, time.Now().Add(time.Second))
				sqltest.Require(t, err)
				if !found {
					t.Fatal("missing queued notification")
				}
			}
			for _, c := range []*pushCapture{browser, phone} {
				if (tc.body == "" && len(c.sent) != 0) || (tc.body != "" && (len(c.sent) != 1 || c.sent[0].Alert.Body != tc.body)) {
					t.Fatalf("unexpected preview or suppression, sends=%d", len(c.sent))
				}
			}
		})
	}
}

func TestWebPushApprovalOnlyWhilePending(t *testing.T) {
	s, ctx := sqltest.Database(t)
	side, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "操作详情"})
	sqltest.Require(t, err)
	d, capture := webDispatcher(t, s)
	_, err = s.Submit(ctx, workdata.Submission{SessionID: side.ID, Text: "私密请求"})
	sqltest.Require(t, err)
	w, err := s.Claim(ctx, "test-approval", time.Minute)
	sqltest.Require(t, err)
	action := permissions.Action{Key: "1:test", Name: "browser.manage_windows", Navigation: true, WindowID: "window", Origin: "https://private.example", Summary: "私密操作", Digest: sha256.Sum256([]byte("fixture"))}
	result, err := sqltest.Authorize(ctx, s, w, action)
	sqltest.Require(t, err)
	if result != permissions.AskUser {
		t.Fatal(result)
	}
	parked, err := s.WorkByID(ctx, side.ID, w.ID)
	sqltest.Require(t, err)
	now := time.Now().Add(time.Second)
	capture.result = notificationsdata.Retry
	found, err := d.DispatchOne(ctx, now)
	sqltest.Require(t, err)
	if !found || len(capture.sent) != 1 || capture.sent[0].Alert != (notificationsdata.Alert{Title: "操作详情", Body: "有一项操作等你确认"}) {
		t.Fatal("expected a generic approval notification")
	}
	target, err := s.WebPushTarget(ctx, "test-browser", capture.sent[0].ID)
	sqltest.Require(t, err)
	if target.TargetKind != "session" || target.MessageID != "" || target.SessionID != side.ID {
		t.Fatal(target)
	}
	_, err = s.DecideApproval(ctx, parked.WaitingApprovalID, permissions.Decision{SessionID: side.ID, Revision: 1, Decision: permissions.AllowOnce})
	sqltest.Require(t, err)
	found, err = d.DispatchOne(ctx, now.Add(3*time.Second))
	sqltest.Require(t, err)
	if !found || len(capture.sent) != 1 {
		t.Fatal("settled approval retried")
	}
}

func TestArtifactNotificationsOnceAtFinish(t *testing.T) {
	for _, final := range []string{"", "整理好了"} {
		t.Run("final="+final, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			d, capture := webDispatcher(t, s)
			ios, phone := iosDispatcher(t, s)
			w, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "两份文件"})
			sqltest.Require(t, err)
			w = sqltest.ClaimDelegationFixture(t, s, ctx, w.ID)
			for _, name := range []string{"私密文件1.pdf", "私密文件2.pdf"} {
				_, err = s.WriteArtifact(ctx, w, artifactsdata.ArtifactWrite{Key: name, Signature: common.SHA256Hex([]byte(name)), Path: name, Content: []byte("%PDF-1.7"), MediaType: "application/pdf", File: true, PresentNow: true})
				sqltest.Require(t, err)
			}
			check := func(want int) {
				t.Helper()
				var ios, web int
				sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM ios_notifications),(SELECT count(*) FROM web_push_deliveries)").Scan(&ios, &web))
				if ios != want || web != want {
					t.Fatal(ios, web)
				}
			}
			check(0)
			sqltest.Require(t, s.Finish(ctx, w, final, ""))
			check(1)
			ok, err := d.DispatchOne(ctx, time.Now().Add(time.Second))
			sqltest.Require(t, err)
			want := final
			if want == "" {
				want = "发来一个文件"
			}
			sent, err := ios.DispatchOne(ctx, time.Now().Add(time.Second))
			sqltest.Require(t, err)
			if !ok || !sent || len(capture.sent) != 1 || len(phone.sent) != 1 || capture.sent[0].Alert.Body != want || phone.sent[0].Alert != capture.sent[0].Alert {
				t.Fatal("unexpected attachment notification")
			}
		})
	}
}
