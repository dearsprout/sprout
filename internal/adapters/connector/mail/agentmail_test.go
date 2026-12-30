package mail

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/reset"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	test "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	mailfeature "github.com/dearsprout/sprout/internal/features/mailbox"
	mb "github.com/dearsprout/sprout/internal/features/mailbox/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

const (
	agentMessage = `{"inbox_id":"my-agent@agentmail.to","message_id":"<last@example.org>","from":"First <first@example.org>","subject":"合同","text":"春天的正文\n","labels":["received"],"authentication_results":{"dmarc":"pass","dmarc_domain":"example.org"},"headers":{"Authentication-Results":"forged"}}`
	testAgentKey = "am_us_fixture-only-durable-secret"
	testAgentOTP = "045987"
	signupBody   = `{"username":"my-agent","humanEmail":"first@example.org"}`
	registered   = `{"inbox_id":"my-agent@agentmail.to","api_key":"` + testAgentKey + `","organization_id":"local"}`
)

func localAgentMail(t *testing.T, home string, handler serviceRoundTrip) *AssistantMail {
	t.Helper()
	d := NewAssistantMail(home, func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("unexpected external connection")
		return nil, mb.ErrNetwork
	})
	d.agentMail.Transport = serviceRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme != "https" || r.URL.Host != "api.agentmail.to" || r.URL.RawQuery != "" || r.UserAgent() != "" || r.Referer() != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected destination or headers")
		}
		if _, ok := r.Context().Deadline(); !ok {
			t.Error("missing timeout")
		}
		auth := "Bearer " + testAgentKey
		if r.URL.Path == "/v0/agent/sign-up" {
			auth = ""
		}
		if r.Header.Get("Authorization") != auth {
			t.Error("unexpected authorization")
		}
		return handler(r)
	})
	return d
}

func mailboxRequest(t *testing.T, api http.Handler, method, path, body string, code int) string {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, "http://localhost/api/v1/assistant/mailbox"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	api.ServeHTTP(w, r)
	out := w.Body.String()
	if strings.Contains(out, testAgentKey) || strings.Contains(out, testAgentOTP) || strings.Contains(out, "api_key") {
		t.Fatal("credential or OTP escaped into HTTP response")
	}
	if w.Code != code || strings.HasPrefix(path, "/signup") && w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%s %s: %d %s", method, path, w.Code, out)
	}
	return out
}

func TestAgentMailSignupRestartAndCleanup(t *testing.T) {
	s, ctx := test.Database(t)
	home := t.TempDir()
	f := newMailFixture(t)
	f.SMTPAuth = true
	f.Validity, f.UIDNext = 1, 7
	var calls []string
	build := func() (*AssistantMail, *mailfeature.Service, http.Handler) {
		d := localAgentMail(t, home, func(r *http.Request) (*http.Response, error) {
			if r.Method == "GET" && r.URL.Path == "/v0/inboxes/my-agent@agentmail.to/messages/<last@example.org>" {
				return testResponse(200, agentMessage)
			}
			calls = append(calls, r.URL.Path)
			raw, err := io.ReadAll(r.Body)
			test.Require(t, err)
			if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
				t.Fatal("unexpected signup request")
			}
			switch r.URL.Path {
			case "/v0/agent/sign-up":
				if string(raw) != `{"human_email":"first@example.org","username":"my-agent"}` {
					t.Fatal("extra signup data")
				}
				a, err := s.Account(ctx)
				test.Require(t, err)
				if a.Key == "" || a.State != mb.PendingVerification || len(a.OwnerAddresses) != 0 {
					t.Fatal("registration was not reserved before network access")
				}
				return testResponse(200, registered)
			case "/v0/agent/human":
				if string(raw) != `{"human_email":"first@example.org"}` {
					t.Fatal("resend changed the human address")
				}
				return testResponse(200, string(raw))
			case "/v0/agent/verify":
				if string(raw) != `{"otp_code":"`+testAgentOTP+`"}` {
					t.Fatal("unexpected verify body")
				}
				return testResponse(200, `{"verified":true}`)
			default:
				t.Fatal("unexpected API endpoint")
				return nil, mb.ErrNetwork
			}
		})
		d.transport = f
		svc := mailfeature.New(s, d, nil)
		return d, svc, server.New(s, server.Config{Mailbox: svc})
	}
	d, _, api := build()
	call := func(method, path, body string, code int) string {
		t.Helper()
		return mailboxRequest(t, api, method, path, body, code)
	}
	if !strings.Contains(call("GET", "", "", 200), `"signup":true`) {
		t.Fatal("provider discovery")
	}
	call("POST", "", `{"provider":"agentmail","address":"a@agentmail.to","authorizationCode":"manual"}`, 400)
	call("POST", "/signup", `{"username":"a","humanEmail":"first@example.org","host":"other.org"}`, 400)
	call("POST", "/signup", `{"username":"a@elsewhere","humanEmail":"first@example.org"}`, 400)
	call("POST", "/signup", `{"username":"a","humanEmail":"a@agentmail.to"}`, 400)
	pending := call("POST", "/signup", signupBody, 201)
	if !strings.Contains(pending, `"state":"pending_verification"`) || !strings.Contains(pending, `"ownerAddresses":[]`) || !strings.Contains(pending, `"humanEmail":"first@example.org"`) || strings.Contains(pending, "signup_unknown") {
		t.Fatal(pending)
	}
	call("POST", "/signup", signupBody, 409)
	call("POST", "", `{}`, 409)
	call("PATCH", "", `{"paused":false}`, 409)
	call("POST", "/signup/verify", `{"code":"12345a"}`, 400)
	a, err := s.Account(ctx)
	test.Require(t, err)
	file := string(d.file(a.Key))
	info, err := os.Stat(file)
	test.Require(t, err)
	data, err := os.ReadFile(file)
	test.Require(t, err)
	if info.Mode().Perm() != 0600 || !bytes.Contains(data, []byte(testAgentKey)) || strings.Contains(pending, a.Key) || f.Trace() != "" {
		t.Fatal("key was not kept private, or mail connected before verification")
	}

	path := os.Getenv("SPROUT_TEST_DATABASE_PATH")
	s.Close()
	s, err = sqlite.Open(ctx, path, policies.New())
	test.Require(t, err)
	t.Cleanup(s.Close)
	test.Require(t, s.Migrate(ctx))
	d, svc, api := build()
	if call("GET", "", "", 200) != pending {
		t.Fatal("signup lost across restart")
	}
	call("POST", "/signup/resend", "", 200)
	verify := `{"code":"` + testAgentOTP + `"}`
	verified := call("POST", "/signup/verify", verify, 200)
	if !strings.Contains(verified, `"state":"connecting"`) || !strings.Contains(verified, `"ownerAddresses":["first@example.org"]`) || strings.Contains(verified, "humanEmail") || !strings.Contains(verified, `"sendApproval":"always"`) {
		t.Fatal(verified)
	}
	call("POST", "/signup/verify", verify, 409)
	call("POST", "/signup/resend", "", 409)
	call("DELETE", "/signup", "", 409)
	call("POST", "/signup", signupBody, 409)
	call("PATCH", "", `{"authorizationCode":"other"}`, 400)

	syncUntil := func(next uint32) {
		t.Helper()
		run, cancel := context.WithTimeout(ctx, 5*time.Second)
		done := make(chan struct{})
		go func() { defer close(done); svc.Run(run) }()
		defer func() { cancel(); <-done }()
		for {
			a, err = s.Account(run)
			test.Require(t, err)
			if a.State == "connected" && a.Next == next {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	syncUntil(7)
	if a.Validity != 1 || a.Next != 7 || !strings.Contains(f.Trace(), "AUTH") || !strings.Contains(f.Trace(), "EXAMINE") || strings.Contains(f.Trace(), "UID SEARCH") || len(f.Deliveries) != 0 {
		t.Fatal("unexpected initial sync or delivery")
	}
	m, cred, err := d.credentials(a)
	test.Require(t, err)
	if m.imap != "imap.agentmail.to" || m.smtp != "smtp.agentmail.to" || m.startTLS || m.imapUpgrade || cred.Secret != testAgentKey || cred.Address != "my-agent@agentmail.to" {
		t.Fatal("wrong preset or credentials")
	}
	// Deliver a new owner message using the same IMAP, work, approval
	// and SMTP paths as a manually bound mailbox.
	f = newMailFixture(t)
	f.SMTPAuth, f.Validity, f.UIDNext = true, 1, 8
	d.transport = f
	syncUntil(8)
	_, err = s.AdvanceMailbox(ctx, time.Now(), mb.HourlyLimit, false)
	test.Require(t, err)
	work, err := s.Claim(ctx, "worker", time.Minute)
	test.Require(t, err)
	if work.Kind != mb.Kind || work.Text != "春天的正文" {
		t.Fatal("owner message not admitted")
	}
	thread := strings.TrimPrefix(work.SessionID, "mailbox:")
	page, err := svc.Thread(ctx, thread)
	test.Require(t, err)
	if len(page.Messages) != 1 || page.Messages[0].Source != "owner" {
		t.Fatal("wrong source")
	}
	in := page.Messages[0]
	draft := &mb.MailboxApproval{ID: record.NewID(), MessageID: in.ID, InReplyTo: in.MessageID, To: in.From, Subject: "Re: 合同", Body: "回复正文", ExpiresAt: time.Now().Add(mb.ApprovalTTL)}
	test.Require(t, s.FinishMailbox(ctx, work, mb.Outcome{Result: "已处理", Draft: draft}))
	if len(f.Deliveries) != 0 {
		t.Fatal("sent without approval")
	}
	decision := mb.MailboxDecision{Decision: "allow_once", Revision: draft.Revision}
	call("PATCH", "", `{"senderName":"  小芽, \"合同助理\"  "}`, 200)
	renamed, err := s.Account(ctx)
	test.Require(t, err)
	if renamed.Version != a.Version || renamed.Cursor != a.Cursor || renamed.State != "connected" {
		t.Fatal("renaming changed the connection")
	}
	test.Require(t, svc.Decide(ctx, thread, draft.ID, decision))
	if svc.Decide(ctx, thread, draft.ID, decision) == nil || len(f.Deliveries) != 1 || len(f.Rcpts) != 1 || !strings.Contains(f.Rcpts[0], "first@example.org") || strings.Contains(f.Deliveries[0], testAgentKey) {
		t.Fatal("wrong SMTP envelope, repeated send or credential disclosure")
	}
	sent, err := mail.ReadMessage(strings.NewReader(f.Deliveries[0]))
	test.Require(t, err)
	checkAssistantSender(t, f, sent.Header, `小芽, "合同助理"`, a.Address)
	if !strings.HasSuffix(sent.Header.Get("Message-ID"), "@agentmail.to>") || sent.Header.Get("In-Reply-To") != "<last@example.org>" || strings.Contains(f.Deliveries[0], "sprout.local") {
		t.Fatal("unexpected outgoing identifiers")
	}
	for _, table := range []string{"mailbox_messages", "mailbox_settings", "activity_events", "work_items", "messages"} {
		rows := test.SnapshotRows(t, s, ctx, "SELECT * FROM "+table)
		if bytes.Contains(rows, []byte(testAgentKey)) || bytes.Contains(rows, []byte(testAgentOTP)) {
			t.Fatal("secret in " + table)
		}
	}
	data, err = os.ReadFile(file)
	test.Require(t, err)
	if bytes.Contains(data, []byte(testAgentOTP)) || strings.Contains(f.Trace(), testAgentKey) {
		t.Fatal("sensitive data persisted or logged")
	}
	call("DELETE", "", "", 204)
	if _, err = os.Stat(file); !errors.Is(err, os.ErrNotExist) || !strings.Contains(call("GET", "/threads", "", 200), `"items":[]`) {
		t.Fatal("unbind did not clear local credentials and mail")
	}
	call("POST", "/signup", signupBody, 201)
	call("DELETE", "/signup", "", 204)
	if entries, err := os.ReadDir(d.dir); err != nil || len(entries) != 0 {
		t.Fatal("cancel left credentials")
	}
	call("POST", "/signup", signupBody, 201)
	test.Require(t, s.ResetUserState(ctx))
	test.Require(t, (reset.Files{Home: home, Workspace: t.TempDir(), Instance: "fixture"}).Erase(ctx))
	if _, err = os.Stat(d.dir); !errors.Is(err, os.ErrNotExist) || !strings.Contains(call("GET", "", "", 200), `"state":"unbound"`) {
		t.Fatal("reset left signup state")
	}
	if !slices.Equal(calls, []string{"/v0/agent/sign-up", "/v0/agent/human", "/v0/agent/verify", "/v0/agent/sign-up", "/v0/agent/sign-up"}) {
		t.Fatal("unexpected registration or deletion", calls)
	}
}

func TestAgentMailRegistrationAndVerificationErrors(t *testing.T) {
	s, ctx := test.Database(t)
	home := t.TempDir()
	status, reply, calls := 0, "", 0
	build := func() http.Handler {
		d := localAgentMail(t, home, func(r *http.Request) (*http.Response, error) {
			calls++
			if status == 0 {
				return nil, errors.New(testAgentKey + " " + testAgentOTP)
			}
			if status == 307 {
				v, _ := testResponse(status, "")
				v.Header.Set("Location", "https://other.invalid/")
				return v, nil
			}
			return testResponse(status, reply)
		})
		return server.New(s, server.Config{Mailbox: mailfeature.New(s, d, nil)})
	}
	api := build()
	call := func(method, path, body string, code int) string {
		t.Helper()
		return mailboxRequest(t, api, method, path, body, code)
	}
	for _, tc := range []struct {
		status int
		reply  string
		want   error
	}{
		{400, `{"code":"resource_taken","message":"` + testAgentKey + `"}`, mb.ErrSignupTaken},
		{409, `{"message":"username taken"}`, mb.ErrSignupTaken},
		{400, `{"code":"validation_error","errors":[{"message":"domain not allowed"}]}`, mb.ErrSignupDomain},
		{422, `{"message":"invalid name"}`, mb.ErrSignupRejected},
		{429, `{}`, mb.ErrRateLimit},
	} {
		status, reply = tc.status, tc.reply
		code := 400
		if status == 429 {
			code = 429
		}
		if !strings.Contains(call("POST", "/signup", signupBody, code), tc.want.Error()) || !strings.Contains(call("GET", "", "", 200), `"state":"unbound"`) {
			t.Error("incorrect definitive failure", tc.status)
		}
	}
	verify := `{"code":"` + testAgentOTP + `"}`
	for _, tc := range []struct {
		status int
		reply  string
	}{
		{0, ""}, {307, ""}, {408, ""}, {503, registered}, {200, "{"}, {200, `{"inbox_id":"wrong@agentmail.to","api_key":"` + testAgentKey + `"}`},
		{200, registered + strings.Repeat(" ", 64<<10)},
	} {
		status, reply = tc.status, tc.reply
		before := calls
		if !strings.Contains(call("POST", "/signup", signupBody, 502), mb.ErrSignupUnknown.Error()) {
			t.Fatal("ambiguous registration treated as rejected")
		}
		api = build()
		if !strings.Contains(call("GET", "", "", 200), `"errorCode":"signup_unknown"`) {
			t.Fatal("lost unknown result")
		}
		call("POST", "/signup", signupBody, 409)
		call("POST", "/signup/resend", "", 502)
		call("POST", "/signup/verify", verify, 502)
		call("DELETE", "/signup", "", 204)
		if calls != before+1 {
			t.Fatal("registration retried after ambiguous result")
		}
	}
	status, reply = 200, registered
	call("POST", "/signup", signupBody, 201)
	for _, tc := range []struct {
		status int
		reply  string
		code   int
		want   error
	}{
		{400, `{"message":"invalid OTP ` + testAgentOTP + `"}`, 400, mb.ErrOTPInvalid},
		{200, `{"verified":false}`, 400, mb.ErrOTPInvalid},
		{400, `{"code":"validation_error","message":"OTP expired"}`, 400, mb.ErrOTPExpired},
		{403, `{"code":"limit_exceeded"}`, 400, mb.ErrOTPLimit},
		{429, `{"message":"too many attempts"}`, 400, mb.ErrOTPLimit},
		{401, `{"code":"unknown_api_key"}`, 400, mb.ErrSignupKey},
		{429, `{"code":"rate_limit_exceeded"}`, 429, mb.ErrRateLimit},
		{503, registered, 502, mb.ErrSignupUnavailable},
		{0, "", 502, mb.ErrSignupUnavailable},
	} {
		status, reply = tc.status, tc.reply
		if !strings.Contains(call("POST", "/signup/verify", verify, tc.code), tc.want.Error()) {
			t.Fatal("wrong verification error", tc.status, tc.want)
		}
		a, err := s.Account(ctx)
		test.Require(t, err)
		if a.State != mb.PendingVerification || len(a.OwnerAddresses) > 0 {
			t.Fatal("failed verification activated mailbox")
		}
	}
}

func TestAgentMailIMAPMessageCorrelation(t *testing.T) {
	f, _, a := assistantFixture(t)
	a.Provider, a.Address, a.State = mb.AgentMail, "my-agent@agentmail.to", "connected"
	a.HumanEmail = "first@example.org"
	status, reply, calls := 200, agentMessage, 0
	d := localAgentMail(t, t.TempDir(), func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v0/agent/sign-up" {
			return testResponse(200, registered)
		}
		if r.Method != "GET" || r.URL.EscapedPath() != "/v0/inboxes/my-agent@agentmail.to/messages/%3Clast@example.org%3E" {
			t.Fatal("incorrect message lookup", r.URL.EscapedPath())
		}
		calls++
		return testResponse(status, reply)
	})
	d.transport = f
	test.Require(t, d.Signup(t.Context(), a))
	read := func() mb.Incoming {
		t.Helper()
		b, err := d.Open(t.Context(), a)
		test.Require(t, err)
		defer b.Close()
		in, err := b.Read(7)
		test.Require(t, err)
		if in.AuthResults != "" || in.ReceivedHop != "" {
			t.Fatal("used IMAP trace instead of service results")
		}
		return in
	}
	if in := read(); in.Authentication.DMARC != "pass" || in.Authentication.DMARCDomain != "example.org" || !slices.Equal(in.Labels, []string{"received"}) {
		t.Fatal("valid API result missing", in)
	}
	for _, label := range []string{"blocked", "unauthenticated", "spam"} {
		reply = strings.Replace(agentMessage, "received", label, 1)
		if !slices.Equal(read().Labels, []string{label}) {
			t.Fatal("lost restricted label", label)
		}
	}
	for _, tc := range []struct{ original, replacement string }{
		{"my-agent@agentmail.to", "other@agentmail.to"},
		{"last@example.org", "another@example.org"},
		{"last@example.org", "Last@example.org"},
		{"first@example.org", "fake@example.org"},
		{"First <first@example.org>", "first@example.org, second@example.org"},
		{"合同", "其他标题"},
		{"春天的正文", "不同正文"},
		{`"labels"`, `"unknown_labels"`},
		{`"authentication_results"`, `"unknown"`},
		{`"dmarc":"pass","dmarc_domain"`, `"spf":"pass","spf_domain"`},
	} {
		reply = strings.Replace(agentMessage, tc.original, tc.replacement, 1)
		if in := read(); in.Authentication != (mb.Authentication{}) {
			t.Fatal("trusted mismatched message or insufficient evidence", tc.original)
		}
	}
	status, reply = 503, agentMessage
	if read().Authentication != (mb.Authentication{}) {
		t.Fatal("trusted failed lookup")
	}
	status, reply = 200, agentMessage+strings.Repeat(" ", 4<<20)
	if read().Authentication != (mb.Authentication{}) {
		t.Fatal("trusted oversized response")
	}
	before, original := calls, f.Raw
	reply = agentMessage
	for _, raw := range []string{
		"Message-ID: <other@example.org>\r\n" + original,
		strings.Replace(original, "<last@example.org>", "<last@example.org> trailing junk", 1),
		strings.Replace(original, "<last@example.org>", "", 1),
		"From: first@example.org\r\n" + original,
	} {
		f.Raw = raw
		if read().Authentication != (mb.Authentication{}) || calls != before {
			t.Fatal("looked up ambiguous IMAP message")
		}
	}
}

func TestAgentMailOnlyDialsInstanceRoute(t *testing.T) {
	calls := 0
	d := NewAssistantMail(t.TempDir(), func(_ context.Context, network, address string) (net.Conn, error) {
		calls++
		if network != "tcp" || address != "api.agentmail.to:443" {
			t.Error("unexpected route", network, address)
		}
		return nil, errors.New("local route unavailable")
	})
	a := mb.Account{MailboxSettings: mb.MailboxSettings{Provider: mb.AgentMail, Address: "my-agent@agentmail.to"}, Key: record.NewID(), HumanEmail: "first@example.org"}
	if err := d.Signup(t.Context(), a); !errors.Is(err, mb.ErrSignupUnknown) || calls != 1 {
		t.Fatal(err, calls)
	}
}
