package mailbox_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	test "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/features/mailbox"
	mb "github.com/dearsprout/sprout/internal/features/mailbox/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

type driver struct {
	mb.Driver
	key        string
	sends      int
	senderName string
	err        error
}

func (d *driver) Providers() []mb.MailboxProvider {
	return []mb.MailboxProvider{{ID: "gmail"}, {ID: "custom", Custom: true}}
}
func (d *driver) Verify(_ context.Context, a mb.Account, code string) (mb.Cursor, error) {
	if code == "reject" {
		return mb.Cursor{}, mb.ErrLogin
	}
	d.key = a.Key
	return mb.Cursor{Validity: 99, Next: 7}, nil
}
func (d *driver) ForgetExcept(k string) error { d.key = k; return nil }
func (d *driver) Send(_ context.Context, a mb.Account, r mb.Reply) error {
	if a.Key != d.key || r.To != "owner@example.org" || r.InReplyTo != "one@sender" || r.Body != "回复正文" {
		return mb.ErrStale
	}
	d.sends++
	d.senderName = a.SenderName
	return d.err
}
func setup(t *testing.T) (*sqlite.Store, *driver, *mailbox.Service) {
	t.Helper()
	s, ctx := test.Database(t)
	d := new(driver)
	svc := mailbox.New(s, d, nil)
	state, err := svc.Bind(ctx, mb.MailboxBind{MailboxSettings: mb.MailboxSettings{Address: "a@gmail.com", OwnerAddresses: []string{"owner@example.org"}, Provider: "gmail"}, AuthorizationCode: "fixture-code"})
	test.Require(t, err)
	if state.State != "connecting" || !state.SenderVerification || state.SendApproval != "always" {
		t.Fatal(state)
	}
	return s, d, svc
}
func receive(t *testing.T, s *sqlite.Store, key, source string, refs ...string) mb.Incoming {
	t.Helper()
	ctx := t.Context()
	a, err := s.Account(ctx)
	test.Require(t, err)
	in := mb.Incoming{UID: a.Next, References: refs, Outer: "请查天气并用邮件回复", MailboxMessage: mb.MailboxMessage{From: "owner@example.org", ID: record.NewID(), MessageID: key, Subject: "天气", Source: source, Status: "received", Body: "请查天气并用邮件回复\n> 引用原文", ReceivedAt: time.Now()}}
	in.Snippet = mb.Snippet(in.Body)
	a.Next++
	test.Require(t, s.SyncMailbox(ctx, a, &in))
	return in
}
func claim(t *testing.T, s *sqlite.Store, now time.Time, n int) work.Work {
	t.Helper()
	more, err := s.AdvanceMailbox(t.Context(), now, n, false)
	test.Require(t, err)
	if !more {
		t.Fatal("work not admitted")
	}
	w, err := s.Claim(t.Context(), "worker", time.Minute)
	test.Require(t, err)
	if w.Kind != "mailbox" || !w.BackgroundSilent || !w.Background || !w.Scheduled || !strings.HasPrefix(w.SessionID, "mailbox:") {
		t.Fatalf("wrong scope %+v", w.Submission)
	}
	return w
}
func TestMailboxDurabilityCleanupAndRate(t *testing.T) {
	s, _, svc := setup(t)
	ctx := t.Context()
	one := receive(t, s, "one@sender", "owner")
	receive(t, s, "one@sender", "owner")
	receive(t, s, "two@sender", "owner", "one@sender")
	receive(t, s, "third@sender", "external")
	page, err := svc.Threads(ctx, "", 1)
	test.Require(t, err)
	if len(page.Items) != 1 || page.NextCursor == "" {
		t.Fatal(page)
	}
	page, err = svc.Threads(ctx, page.NextCursor, 1)
	test.Require(t, err)
	thread := page.Items[0].ID
	v, err := svc.Thread(ctx, thread)
	test.Require(t, err)
	if len(v.Messages) != 2 || v.Messages[0].ID != one.ID {
		t.Fatal(v)
	}
	now := time.Now().UTC()
	w := claim(t, s, now, 1)
	if _, err = s.Submit(ctx, work.Submission{SessionID: w.SessionID, Text: "not an email"}); !errors.Is(err, record.ErrInvalid) {
		t.Fatal("chat crossed boundary", err)
	}
	test.Require(t, s.Finish(ctx, w, "", "inference failed"))
	test.Require(t, svc.Retry(ctx, thread, one.ID))
	if more, err := s.AdvanceMailbox(ctx, now, 1, false); err != nil || more {
		t.Fatal(more, err)
	}
	w = claim(t, s, now.Add(time.Hour), 1)
	test.Require(t, s.FinishMailbox(ctx, w, mb.Outcome{Result: "第一封已办"}))
	next := claim(t, s, now.Add(2*time.Hour), 1)
	if next.SessionID != w.SessionID || next.ID == w.ID {
		t.Fatal("incorrect thread isolation")
	}
	data, err := s.MailContext(ctx, next)
	test.Require(t, err)
	if len(data.Prior) != 1 || data.Prior[0].Result != "第一封已办" {
		t.Fatal(data)
	}
	test.Require(t, svc.Unbind(ctx))
	var leftovers int
	test.Require(t, s.Pool.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM mailbox_messages)+(SELECT count(*) FROM mailbox_runs)+(SELECT count(*) FROM mailbox_message_links)+(SELECT count(*) FROM sessions WHERE session_id LIKE 'mailbox:%')+(SELECT count(*) FROM work_items WHERE kind='mailbox')+(SELECT count(*) FROM pragma_foreign_key_check)`).Scan(&leftovers))
	if leftovers != 0 {
		t.Fatal(leftovers)
	}
	if s.FinishMailbox(ctx, next, mb.Outcome{Result: "stale"}) == nil {
		t.Fatal("late worker survived unbind")
	}
}
func TestMailboxDecisions(t *testing.T) {
	for _, mode := range []string{"allow_once", "deny", "expire", "unknown", "failed", "changed", "crash", "removed"} {
		t.Run(mode, func(t *testing.T) {
			s, d, svc := setup(t)
			ctx := t.Context()
			one := receive(t, s, "one@sender", "owner")
			now := time.Now().UTC()
			w := claim(t, s, now, 30)
			thread := strings.TrimPrefix(w.SessionID, "mailbox:")
			draft := &mb.MailboxApproval{ID: record.NewID(), MessageID: one.ID, InReplyTo: one.MessageID, To: one.From, Subject: "Re: 天气", Body: "回复正文", ExpiresAt: now.Add(5 * time.Minute)}
			test.Require(t, s.FinishMailbox(ctx, w, mb.Outcome{Result: "已查", Draft: draft}))
			v, err := svc.Thread(ctx, thread)
			test.Require(t, err)
			if len(v.PendingApprovals) != 1 {
				t.Fatal(v)
			}
			a := v.PendingApprovals[0]
			input := mb.MailboxDecision{Decision: "allow_once", Revision: a.Revision}
			checkIncoming := func() {
				t.Helper()
				page, err := svc.Threads(ctx, "", 1)
				test.Require(t, err)
				if len(page.Items) != 1 || page.Items[0].Outgoing || page.Items[0].Snippet != one.Snippet || !page.Items[0].ReceivedAt.Equal(one.ReceivedAt) {
					t.Fatal("expected original incoming summary", page)
				}
			}
			checkIncoming()
			if svc.Decide(ctx, "other", a.ID, input) == nil {
				t.Fatal("cross-thread approval")
			}
			want := "sent"
			switch mode {
			case "allow_once":
				svc.AssistantName = func() string { return "新名字" }
			case "deny":
				input.Decision = "deny"
				want = "denied"
			case "expire":
				_, err = s.AdvanceMailbox(ctx, now.Add(6*time.Minute), 30, false)
				test.Require(t, err)
				want = "expired"
			case "failed":
				d.err = mb.ErrLogin
				want = "pending"
			case "unknown":
				d.err = mb.ErrUnknown
				want = "unknown"
			case "changed":
				_, err = s.Pool.ExecContext(ctx, `UPDATE mailbox_messages SET draft_json=json_set(draft_json,'$.body','changed')`)
				test.Require(t, err)
				want = "pending"
			case "crash":
				account, err := s.Account(ctx)
				test.Require(t, err)
				_, err = s.Consume(ctx, thread, a.ID, input, account, now)
				test.Require(t, err)
				checkIncoming()
				_, err = s.AdvanceMailbox(ctx, now, 30, true)
				test.Require(t, err)
				want = "unknown"
			case "removed":
				_, err = svc.Update(ctx, mb.MailboxPatch{OwnerAddresses: &[]string{}})
				test.Require(t, err)
				want = "revoked"
			}
			before := time.Now()
			err = svc.Decide(ctx, thread, a.ID, input)
			if mode == "allow_once" || mode == "deny" {
				test.Require(t, err)
			} else if err == nil {
				t.Fatal("unexpected approval")
			}
			if mode == "allow_once" {
				page, err := svc.Threads(ctx, "", 1)
				test.Require(t, err)
				item := page.Items[0]
				if d.senderName != "新名字" || !item.Outgoing || item.Snippet != a.Body || item.ReceivedAt.Before(before) || item.ReceivedAt.After(time.Now()) {
					t.Fatal("wrong sent summary or sender", item, d.senderName)
				}
				_, err = s.Pool.ExecContext(ctx, `UPDATE mailbox_messages SET draft_json=json_remove(draft_json,'$.sentAt','$.sentAfterSeq')`)
				test.Require(t, err)
				page, err = svc.Threads(ctx, "", 1)
				test.Require(t, err)
				var updated time.Time
				test.Require(t, s.Pool.QueryRowContext(ctx, "SELECT updated_at FROM work_items WHERE work_id=?", w.ID).Scan(&updated))
				if !page.Items[0].Outgoing || !page.Items[0].ReceivedAt.Equal(updated) {
					t.Fatal("missing time fallback", page)
				}
			} else {
				checkIncoming()
			}
			if mode == "failed" {
				state, e := svc.Status(ctx)
				if e != nil || state.ErrorCode != "auth_failed" {
					t.Fatal(e, state)
				}
				code := "new-test-code"
				_, e = svc.Update(ctx, mb.MailboxPatch{AuthorizationCode: &code})
				test.Require(t, e)
				test.Require(t, svc.Retry(ctx, thread, one.ID))
				next, e := svc.Thread(ctx, thread)
				if e != nil || len(next.PendingApprovals) != 1 || next.PendingApprovals[0].Revision == input.Revision || next.PendingApprovals[0].ID == a.ID {
					t.Fatal(e, next)
				}
			} else if mode == "unknown" && svc.Retry(ctx, thread, one.ID) == nil {
				t.Fatal("retried unknown delivery")
			}
			if err = svc.Decide(ctx, thread, a.ID, input); err == nil {
				t.Fatal("replay")
			}
			v, err = svc.Thread(ctx, thread)
			test.Require(t, err)
			if v.Messages[0].ReplyStatus != want || v.Messages[0].Retryable || d.sends != map[string]int{"allow_once": 1, "unknown": 1, "failed": 1}[mode] {
				t.Fatalf("%+v sent=%d", v, d.sends)
			}
		})
	}
}
func TestMailboxLatestReplyAndPagination(t *testing.T) {
	s, _, svc := setup(t)
	ctx := t.Context()
	one := receive(t, s, "one@sender", "owner")
	w := claim(t, s, time.Now(), 30)
	thread := strings.TrimPrefix(w.SessionID, "mailbox:")
	body := "  第一段\r\n\t " + strings.Repeat("回", 130)
	draft := &mb.MailboxApproval{ID: record.NewID(), MessageID: one.ID, InReplyTo: one.MessageID, To: one.From, Body: body, ExpiresAt: time.Now().Add(mb.ApprovalTTL)}
	test.Require(t, s.FinishMailbox(ctx, w, mb.Outcome{Result: "已查", Draft: draft}))
	receive(t, s, "two@sender", "external", one.MessageID)
	receive(t, s, "other@sender", "external")
	first, err := svc.Threads(ctx, "", 1)
	test.Require(t, err)
	a, err := s.Account(ctx)
	test.Require(t, err)
	_, err = s.Consume(ctx, thread, draft.ID, mb.MailboxDecision{Decision: "allow_once", Revision: draft.Revision}, a, time.Now())
	test.Require(t, err)
	test.Require(t, s.Sent(ctx, draft.ID, "sent", ""))
	page, err := svc.Threads(ctx, "", 1)
	test.Require(t, err)
	if page.Items[0].ID == thread || page.Items[0].Outgoing || page.NextCursor == "" || page.NextCursor != first.NextCursor {
		t.Fatal("sending moved the thread", page)
	}
	page, err = svc.Threads(ctx, page.NextCursor, 1)
	test.Require(t, err)
	item := page.Items[0]
	if item.ID != thread || !item.Outgoing || item.Snippet != "第一段 "+strings.Repeat("回", 116) || item.Source != "external" || page.NextCursor != "" {
		t.Fatal("wrong reply preview", page)
	}
	next := receive(t, s, "three@sender", "external", one.MessageID)
	page, err = svc.Threads(ctx, "", 1)
	test.Require(t, err)
	if page.Items[0].ID != thread || page.Items[0].Outgoing || !page.Items[0].ReceivedAt.Equal(next.ReceivedAt) || page.Items[0].Snippet != next.Snippet {
		t.Fatal("new incoming message should replace reply", page)
	}
}

func TestMailboxHTTPAndReset(t *testing.T) {
	s, ctx := test.Database(t)
	d := new(driver)
	svc := mailbox.New(s, d, nil)
	name := "小芽"
	svc.AssistantName = func() string { return name }
	api := server.New(s, server.Config{Mailbox: svc})
	call := func(method, path, body string, code int) string {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, "http://localhost/api/v1/assistant/mailbox"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		api.ServeHTTP(w, r)
		if w.Code != code || strings.Contains(w.Body.String(), "private-value") {
			t.Fatal(method, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	checkName := func(raw, want string) {
		t.Helper()
		var state mb.MailboxState
		test.Require(t, json.Unmarshal([]byte(raw), &state))
		if state.SenderName != want {
			t.Fatalf("senderName %q, want %q", state.SenderName, want)
		}
	}
	checkName(call("GET", "", "", 200), name)
	call("POST", "", `{"provider":"custom","address":"a@x.org","authorizationCode":"private-value","imap":{"host":"127.0.0.1","port":143,"encryption":"starttls"},"smtp":{"host":"smtp.example.org","port":25,"encryption":"none"}}`, 400)
	body := `{"provider":"gmail","address":"a@gmail.com","authorizationCode":"private-value","ownerAddresses":["owner@example.org"]}`
	call("POST", "", strings.Replace(body, "{", `{"senderName":"bad\n",`, 1), 400)
	checkName(call("POST", "", strings.Replace(body, "{", `{"senderName":"  邮件助理  ",`, 1), 201), "邮件助理")
	call("POST", "", body, 409)
	name = "芽芽"
	checkName(call("GET", "", "", 200), "邮件助理")
	checkName(call("PATCH", "", `{"senderName":""}`, 200), name)
	name = "阿芽"
	checkName(call("GET", "", "", 200), name)
	for _, bad := range []string{"\n名字", "尾部\r", "A\r\nBcc: me@example.org", "名\t字", "\x00", "a\x7f", "\u0085", "\u2028", "名\u2029字", strings.Repeat("芽", 65)} {
		raw, err := json.Marshal(mb.MailboxPatch{SenderName: &bad})
		test.Require(t, err)
		call("PATCH", "", string(raw), 400)
	}
	checkName(call("GET", "", "", 200), name)
	limit := strings.Repeat("芽", 64)
	checkName(call("PATCH", "", `{"senderName":"　`+limit+`  "}`, 200), limit)
	receive(t, s, "one@sender", "owner")
	checkName(call("PATCH", "", `{"paused":true}`, 200), limit)
	call("PATCH", "", `{"authorizationCode":"reject"}`, 400)
	checkName(call("PATCH", "", `{"authorizationCode":"private-value","paused":false}`, 200), limit)
	a, err := s.Account(ctx)
	test.Require(t, err)
	if a.Next != 8 || a.Key != d.key {
		t.Fatal("lost progress")
	}
	call("PATCH", "", `{"sendApproval":"never"}`, 400)
	if !strings.Contains(call("GET", "/threads?limit=1", "", 200), `"outgoing":false`) {
		t.Fatal("missing incoming direction")
	}
	events, err := s.ActivityEvents(ctx, 0)
	test.Require(t, err)
	var state, update bool
	for _, e := range events {
		state = state || e.Kind == "mailbox.updated"
		update = update || e.Kind == "mailbox.thread_updated" && e.MailThreadID != ""
	}
	if !state || !update {
		t.Fatal(events)
	}
	test.Require(t, s.ResetUserState(ctx))
	unbound := call("GET", "", "", 200)
	checkName(unbound, name)
	if !strings.Contains(unbound, `"state":"unbound"`) {
		t.Fatal("reset")
	}
	p, err := s.Threads(ctx, "", 1)
	test.Require(t, err)
	if len(p.Items) > 0 {
		t.Fatal(p)
	}
	checkName(call("POST", "", body, 201), name)
	checkName(call("PATCH", "", `{"senderName":"新名字","paused":true}`, 200), "新名字")
	call("DELETE", "", "", 204)
	checkName(call("GET", "", "", 200), name)
}
func TestMailboxResumeRunAndDeliver(t *testing.T) {
	s, _, _ := setup(t)
	ctx := t.Context()
	receive(t, s, "one@sender", "owner")
	w := claim(t, s, time.Now(), 30)
	test.PinPrompts(t, s, w)
	_, err := s.Pool.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at='2000-01-01 00:00:00.000000000+00:00' WHERE work_id=?`, w.ID)
	test.Require(t, err)
	s.Close()
	s, err = sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	test.Require(t, err)
	defer s.Close()
	test.Require(t, s.Migrate(ctx))
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), `"name":"process__exec"`) || !strings.Contains(string(raw), "请查天气") || !strings.Contains(string(raw), "replyRequest") {
			t.Error("wrong request or permissions")
		}
		res.Header().Set("Content-Type", "application/json")
		data, _ := json.Marshal(`{"result":"晴天","replyBody":"回复正文","replyRequest":"用邮件回复"}`)
		fmt.Fprintf(res, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":%s}}]}`, data)
	}))
	defer model.Close()
	rt := test.NewRuntime(s, inference.Config{Endpoint: model.URL, Model: "fixture"}, nil, nil, nil, nil)
	run, stop := context.WithTimeout(ctx, 6*time.Second)
	done := make(chan error, 1)
	go func() { done <- rt.Run(run) }()
	var state, why string
	for run.Err() == nil {
		err = s.Pool.QueryRowContext(ctx, "SELECT status,coalesce(terminal_reason,'') FROM work_items WHERE work_id=?", w.ID).Scan(&state, &why)
		if err != nil || state == "failed" || state == "completed" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	stop()
	test.Require(t, <-done)
	test.Require(t, err)
	if state != "completed" || calls.Load() != 1 {
		t.Fatalf("state %q reason %q calls %d", state, why, calls.Load())
	}
	thread := strings.TrimPrefix(w.SessionID, "mailbox:")
	v, err := s.Thread(ctx, thread)
	test.Require(t, err)
	if len(v.PendingApprovals) != 1 || v.Messages[0].Result != "晴天" {
		t.Fatal(v)
	}
	var count int
	test.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM message_parts r JOIN session_settings p USING(session_id) JOIN messages m USING(event_seq) WHERE p.is_primary AND m.role='assistant' AND cards_json->>'$[0].kind'='mail_thread' AND cards_json->>'$[0].id'=?`, thread).Scan(&count))
	if count != 1 {
		t.Fatal("missing main notification", count)
	}
	test.Require(t, s.ClearMailbox(ctx))
}
