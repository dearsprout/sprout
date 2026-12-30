package connector_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	alarms "github.com/dearsprout/sprout/internal/features/alarms/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/security/approval"
	perm "github.com/dearsprout/sprout/internal/security/review/permission"
)

func TestBuiltinDeviceInvocation(t *testing.T) {
	s, ctx := sqltest.Database(t)
	c, err := connector.New()
	sqltest.Require(t, err)
	c, err = c.WithBuiltins(s, t.TempDir(), nil, nil, nil)
	sqltest.Require(t, err)
	const a = "a0b1c2d3-e4f5-4678-9012-abcdef123456"
	const b = "a0b1c2d3-e4f5-4678-9012-abcdef123457"
	const id = "apple_calendar"
	input := cc.Invocation{Command: "list_events", Foreground: true, InstallationID: a, Arguments: json.RawMessage(`{"start":"2026-12-10","end":"2026-12-30","query":"读书"}`)}
	if _, err = c.PrepareInvocation(ctx, id, input); !errors.Is(err, cc.ErrNoIPhone) {
		t.Fatal(err)
	}
	for _, phone := range []string{a, b} {
		_, err = s.RegisterIOSInstallation(ctx, phone, [32]byte{}, alarms.Authorized)
		sqltest.Require(t, err)
		if phone == a {
			if _, err = c.PrepareInvocation(ctx, id, input); !errors.Is(err, cc.ErrConnect) {
				t.Fatal(err)
			}
		}
		_, err = c.PutDeviceCapability(ctx, cc.DeviceCapability{Installation: phone, Capability: "calendar", Authorization: "authorized", Enabled: true})
		sqltest.Require(t, err)
	}
	if _, err = c.PrepareInvocation(ctx, id, input); !errors.Is(err, cc.ErrOffline) {
		t.Fatal(err)
	}
	snap := json.RawMessage(`{"generatedAt":"2026-12-21T01:00:00Z","rangeStart":"2026-12-14","rangeEnd":"2027-02-19","calendars":[],"events":[{"id":"a","calendarId":"x","title":"读书","allDay":true,"start":"2026-12-20","end":"2026-12-21"},{"id":"a","calendarId":"x","title":"其他","allDay":true,"start":"2026-12-25","end":"2026-12-25"}]}`)
	_, err = c.PutDeviceSnapshot(ctx, a, "calendar", snap)
	sqltest.Require(t, err)
	run := func(in cc.Invocation) (string, error) {
		plan, err := c.PrepareInvocation(ctx, id, in)
		if err != nil {
			return "", err
		}
		raw, err := c.InvokeApproved(ctx, id, in, plan.Digest)
		return string(raw), err
	}
	for _, fg := range []bool{true, false} {
		input.Foreground = fg
		out, err := run(input)
		if err != nil || !strings.Contains(out, "snapshot") || !strings.Contains(out, "读书") || strings.Contains(out, "其他") || !strings.Contains(out, "超出") {
			t.Fatal(out, err)
		}
		_, err = c.PollDevice(ctx, a, 0)
		sqltest.Require(t, err)
	}
	_, err = c.PollDevice(ctx, b, 0)
	sqltest.Require(t, err)
	input.Foreground = true
	type response struct {
		output string
		err    error
	}
	ch := make(chan response, 1)
	go func() { out, err := run(input); ch <- response{out, err} }()
	req, err := c.PollDevice(ctx, a, time.Second)
	sqltest.Require(t, err)
	if len(req) != 1 || req[0].Write || req[0].Operation != "calendar.list_events" {
		t.Fatal(req)
	}
	sqltest.Require(t, c.CompleteDevice(a, req[0].ID, cc.DeviceResult{Status: "ok", Output: json.RawMessage(`{"events":[],"truncated":false,"extra":"bad"}`)}))
	result := <-ch
	if result.err != nil || !strings.Contains(result.output, "live") || strings.Contains(result.output, "bad") {
		t.Fatal(result)
	}
	create := cc.Invocation{Command: "create_event", InstallationID: a, Foreground: true, Arguments: json.RawMessage(`{"title":"读书","start":"2026-12-20","end":"2026-12-20","allDay":true}`)}
	go func() { out, err := run(create); ch <- response{out, err} }()
	req, err = c.PollDevice(ctx, a, time.Second)
	sqltest.Require(t, err)
	if len(req) != 1 || !req[0].Write {
		t.Fatal(req)
	}
	sqltest.Require(t, c.CompleteDevice(a, req[0].ID, cc.DeviceResult{Status: "denied", Message: strings.Repeat("拒绝", 900)}))
	result = <-ch
	var denial cc.DeviceFailure
	if !errors.As(result.err, &denial) || denial.Status != "denied" || len([]rune(denial.Message)) > 300 || result.output != "" || errors.Is(result.err, cc.ErrInvocationUnknown) {
		t.Fatal("misclassified device failure")
	}
	in := cc.Invocation{Command: "delete_event", Arguments: json.RawMessage(`{"eventId":"a","span":"future"}`)}
	if _, err = c.PrepareInvocation(ctx, id, in); !errors.Is(err, cc.ErrPermissionDenied) {
		t.Fatal("background write", err)
	}
	in.Foreground = true
	plan, err := c.PrepareInvocation(ctx, id, in)
	sqltest.Require(t, err)
	action := perm.Action{Category: perm.Connectors, ConnectorMode: plan.Mode}
	if approval.Evaluate(perm.Facts{}, perm.Action{Category: perm.Connectors, ConnectorMode: perm.Ask, BackgroundConnectorRead: true}) != perm.Deny {
		t.Fatal("background reads must not bypass approval")
	}
	if approval.Evaluate(perm.Facts{}, action) != perm.AskUser {
		t.Fatal("no approval")
	}
	tree, err := c.MethodPermissions(ctx, id)
	sqltest.Require(t, err)
	_, err = c.SetMethodPermission(ctx, id, cc.MethodPermissionChange{Revision: tree.Revision, MethodID: plan.Method, Mode: "deny"})
	sqltest.Require(t, err)
	if _, err = c.InvokeApproved(ctx, id, in, plan.Digest); !errors.Is(err, cc.ErrPermissionDenied) {
		t.Fatal("stale approval", err)
	}
	_, err = c.PutDeviceCapability(ctx, cc.DeviceCapability{Installation: a, Capability: "calendar", Authorization: "authorized", Enabled: false})
	sqltest.Require(t, err)
	if _, _, err = s.DeviceSnapshot(ctx, a, "calendar"); !errors.Is(err, cc.ErrOffline) {
		t.Fatal(err)
	}
}

func TestZhihuReadProtection(t *testing.T) {
	s, ctx := sqltest.Database(t)
	const secret = "synthetic-secret-not-a-key"
	calls := 0
	empty := false
	unauthorized := false
	echo := false
	transport := zhihuTransport(func(r *http.Request) (*http.Response, error) {
		status := 200
		body := `{"Code":0,"Data":[{"APIID":"zhihu_search","RemainingQuota":2}]}`
		if empty {
			body = strings.Replace(body, "2", "0", 1)
		}
		if r.URL.Path != "/api/v1/quota" {
			if r.URL.Path != "/api/v1/content/zhihu_search" || r.URL.Query().Get("Query") != "最近" || r.URL.Query().Get("Count") != "3" {
				t.Fatal("wrong request")
			}
			calls++
			body = `{"Code":0,"Data":{"Items":[{"Title":"问答","ContentText":"摘要","AuthorName":"作者","Url":"https://www.zhihu.com/question/123","Private":"hidden"}]}}`
			if echo {
				body = strings.Replace(body, "摘要", strings.Repeat("字", 595)+secret, 1)
			}
			if unauthorized {
				status = 401
			}
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	c, err := connector.New()
	sqltest.Require(t, err)
	c, err = c.WithBuiltins(s, t.TempDir(), transport, nil, nil)
	sqltest.Require(t, err)
	_, err = c.SetCredential(ctx, "zhihu", cc.CredentialInput{Fields: map[string]string{"code": secret}})
	sqltest.Require(t, err)
	in := cc.Invocation{Command: "search", Arguments: json.RawMessage(`{"query":"最近","limit":3}`)}
	run := func() (string, error) {
		p, err := c.PrepareInvocation(ctx, "zhihu", in)
		sqltest.Require(t, err)
		if !p.BackgroundRead || p.Mode != "allow" {
			t.Fatal(p)
		}
		out, err := c.InvokeApproved(ctx, "zhihu", in, p.Digest)
		if strings.Contains(string(out), secret) || strings.Contains(string(out), "hidden") {
			t.Fatal("credential leaked")
		}
		return string(out), err
	}
	out, err := run()
	if err != nil || !strings.Contains(out, "作者") || !strings.Contains(out, "摘要") {
		t.Fatal(err)
	}
	empty = true
	if _, err = run(); !errors.Is(err, cc.ErrQuota) || calls != 1 {
		t.Fatal(err, calls)
	}
	empty = false
	echo = true
	if _, err = run(); !errors.Is(err, cc.ErrResponseWithheld) {
		t.Fatal(err)
	}
	unauthorized = true
	if _, err = run(); !errors.Is(err, cc.ErrConnect) {
		t.Fatal(err)
	}
	row, err := c.Get(ctx, "zhihu")
	if err != nil || !row.NeedsReauth {
		t.Fatal(err, row)
	}
}

func TestZhihuParametersPagingAndConnectionStatus(t *testing.T) {
	s, ctx := sqltest.Database(t)
	const secret = "synthetic-private-code"
	var requests []string
	count := 19
	expired := false
	transport := zhihuTransport(func(r *http.Request) (*http.Response, error) {
		requests = append(requests, r.URL.RequestURI())
		body := `{"Code":0,"Data":[{"APIID":"user_data","RemainingQuota":2},{"APIID":"hot_list","RemainingQuota":1}]}`
		switch r.URL.RequestURI() {
		case "/api/v1/quota":
			if expired {
				body = `{"Code":20001}`
			}
		case "/api/v1/content/hot_list?Limit=10":
			body = `{"Code":0,"Data":{"Items":[{"Title":"热榜"}]}}`
		case "/api/v1/user/followees?Limit=50":
			body = `{"Code":10001,"Message":"synthetic-private-code"}`
		case "/api/v1/user/followees":
			// Repeated rows and a last entry with no public fields are still items.
			body = fmt.Sprintf(`{"Code":0,"Data":{"Items":[%s{}],"Paging":{"IsEnd":false,"NextOffset":"20"}}}`, strings.Repeat(`{"Fullname":"同名"},`, count-1))
		default:
			t.Fatalf("unexpected request %s", r.URL.RequestURI())
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	c, err := connector.New()
	sqltest.Require(t, err)
	c, err = c.WithBuiltins(s, t.TempDir(), transport, nil, nil)
	sqltest.Require(t, err)
	r := toolspkg.New(s, nil, nil, nil, nil, c)
	w := workdata.Work{Submission: workdata.Submission{Kind: "chat"}}
	checkStatus := func(want string) {
		t.Helper()
		guide := r.Entries.Get("connector.invoke").Guidance(ctx, w)
		if !strings.Contains(guide, "zhihu，"+want) || strings.Contains(guide, secret) {
			t.Fatal("wrong connector guidance or leaked secret")
		}
		for name, args := range map[string]string{"connector.list_accounts": `{"connector_id":"zhihu"}`, "connector.search": `{"query":"知乎"}`} {
			got := sqltest.Invoke(r, ctx, w, tool.Call{ToolCall: llm.ToolCall{Name: name, Arguments: args}})
			if !strings.Contains(got, `"status":"`+want+`"`) || strings.Contains(got, secret) {
				t.Fatalf("%s: wrong status or leaked secret", name)
			}
		}
	}
	checkStatus("未连接")
	_, err = c.SetCredential(ctx, "zhihu", cc.CredentialInput{Fields: map[string]string{"code": secret}})
	sqltest.Require(t, err)
	checkStatus("已连接")
	invoke := func(command, arguments string) (string, error) {
		t.Helper()
		call := tool.Call{ToolCall: llm.ToolCall{Name: "connector.invoke", ID: "fixture", Arguments: fmt.Sprintf(`{"connector_id":"zhihu","command":%q,"arguments":%s}`, command, arguments)}, Step: 1}
		action, needed, err := r.ApprovalFor(ctx, w, 1, call)
		if err != nil {
			return "", err
		}
		if !needed || action.ConnectorMode != perm.Allow || action.ScopeID == "" {
			t.Fatal("lost connector authorization plan")
		}
		return sqltest.InvokeAuthorized(r, ctx, w, call, action).Content, nil
	}
	if _, err = invoke("hot_list", `{"limit":"10"}`); !errors.Is(err, cc.ErrInvalidInvocation) || !strings.Contains(err.Error(), "JSON 整数") || !strings.Contains(err.Error(), "1–30") || len(requests) != 1 {
		t.Fatal("string limit must fail locally", requests, err)
	}
	if got, err := invoke("hot_list", `{"limit":10}`); err != nil || !strings.Contains(got, "热榜") {
		t.Fatal(got, err)
	}
	if got, err := invoke("followees", `{"limit":50}`); err != nil || !strings.Contains(got, "10001") || !strings.Contains(got, "省略 limit") || strings.Contains(got, secret) {
		t.Fatal("provider rejection must be distinct and sanitized", err)
	}
	for _, size := range []int{19, 20} {
		count = size
		got, err := invoke("followees", `{}`)
		sqltest.Require(t, err)
		var page struct {
			Items      []json.RawMessage
			NextOffset int
		}
		sqltest.Require(t, json.Unmarshal([]byte(got), &page))
		if len(page.Items) != count || page.NextOffset != 20 {
			t.Fatal(got)
		}
	}
	expired = true
	if got, err := invoke("followees", `{}`); err != nil || !strings.Contains(got, "connector.connect") {
		t.Fatal(got, err)
	}
	checkStatus("需重新连接")
	_, err = c.Disconnect(ctx, "zhihu")
	sqltest.Require(t, err)
	checkStatus("未连接")
}
