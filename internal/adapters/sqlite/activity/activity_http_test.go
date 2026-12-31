package activity_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	activitystore "github.com/dearsprout/sprout/internal/adapters/sqlite/activity"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
	agent "github.com/dearsprout/sprout/internal/features/assistant"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

type activityHTTPFixture struct {
	s   *sqlite.Store
	ctx context.Context
	sid string
	w   workdata.Work
	app *httptest.Server
	rt  *agent.Runtime
}

func newActivityHTTP(t *testing.T) *activityHTTPFixture {
	t.Helper()
	s, ctx := sqltest.Database(t)
	p, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "activity fixture"})
	sqltest.Require(t, err)
	w, err := s.Submit(ctx, workdata.Submission{SessionID: p.ID, Kind: "chat", Text: "请检查资料并生成结果"})
	sqltest.Require(t, err)
	w, err = s.Claim(ctx, "activity-test", time.Minute)
	sqltest.Require(t, err)
	app := httptest.NewServer(sqltest.NewSecurityHTTP(s, server.Config{}))
	t.Cleanup(app.Close)
	return &activityHTTPFixture{s, ctx, p.ID, w, app, sqltest.NewRuntime(s, inference.Config{}, nil, nil, nil, nil)}
}

func (f *activityHTTPFixture) request(t *testing.T, method, path string, body any, want int, out any) []byte {
	t.Helper()
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		sqltest.Require(t, err)
	}
	r, err := http.NewRequestWithContext(f.ctx, method, f.app.URL+path, bytes.NewReader(raw))
	sqltest.Require(t, err)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	res, err := f.app.Client().Do(r)
	sqltest.Require(t, err)
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	sqltest.Require(t, err)
	if res.StatusCode != want {
		t.Fatalf("%s %s: %d %s", method, path, res.StatusCode, data)
	}
	if out != nil {
		sqltest.Require(t, json.Unmarshal(data, out))
	}
	return data
}

func (f *activityHTTPFixture) monitor(t *testing.T) {
	t.Helper()
	sqltest.Require(t, f.rt.MonitorActivityOnce(f.ctx, nil))
}

func (f *activityHTTPFixture) tool(t *testing.T, w workdata.Work, id string, output *string, outcome toolresult.Outcome) {
	t.Helper()
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"path":"report.md","content":"synthetic content","api_key":"private-secret-test"}`, ID: id, Name: "artifact.write"}, Step: 1}
	cp := sqltest.RunFixture{Version: 1, Pending: []rttool.Call{call}, Messages: []runagent.Item{runagent.Assistant("", []rttool.Call{call}...)}}
	cp.BeginTool(id, true)
	data, err := json.Marshal(cp)
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.CommitFixture(f.s, f.ctx, w, data))
	if output != nil {
		cp.ClearTool()
		cp.Pending = nil
		cp.Messages = append(cp.Messages, runagent.ToolResult(id, 1, outcome, *output))
		data, err = json.Marshal(cp)
		sqltest.Require(t, err)
		sqltest.Require(t, sqltest.CommitFixture(f.s, f.ctx, w, data))
	}
}

func TestActivityListCursorKeepsSameDayAndTiedThreads(t *testing.T) {
	f := newActivityHTTP(t)
	at := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	ids := []string{f.w.ID}
	for i := 1; i <= 2; i++ {
		w, err := f.s.Submit(f.ctx, workdata.Submission{SessionID: f.sid, Kind: "chat", Text: fmt.Sprintf("任务 %d", i)})
		sqltest.Require(t, err)
		ids = append(ids, w.ID)
	}
	for i, id := range ids {
		created := at
		if i == 0 {
			created = at.Add(time.Microsecond)
		}
		_, err := f.s.Pool.ExecContext(f.ctx, "UPDATE work_items SET created_at=? WHERE work_id=?", common.TimeBind(created), id)
		sqltest.Require(t, err)
		sqltest.Require(t, f.s.Write(f.ctx, func(tx *common.Tx) error {
			snapshot, err := activitystore.ReadActivitySource(f.ctx, tx, id)
			if err != nil {
				return err
			}
			return activitystore.ProjectActivity(f.ctx, tx, snapshot)
		}))
	}
	if ids[1] < ids[2] {
		ids[1], ids[2] = ids[2], ids[1]
	}
	cursor := ""
	for i, id := range ids {
		var list server.ActivityList
		f.request(t, "GET", "/api/v1/activity?limit=1&cursor="+url.QueryEscape(cursor), nil, 200, &list)
		if len(list.Activities) != 1 || list.Activities[0].ID != id || (list.NextCursor == "") != (i == len(ids)-1) {
			t.Fatalf("page %d: %+v", i, list)
		}
		cursor = list.NextCursor
		if i == 0 {
			f.request(t, "GET", "/api/v1/activity?capabilities=other&cursor="+url.QueryEscape(cursor), nil, 400, nil)
		}
	}
}

func TestActivityHTTPMultiStepLazyReports(t *testing.T) {
	f := newActivityHTTP(t)
	// Pure chat is not automatically converted into a task without concrete work.
	f.monitor(t)
	var list server.ActivityList
	f.request(t, "GET", "/api/v1/activity", nil, 200, &list)
	if len(list.Activities) != 0 {
		t.Fatal(list)
	}
	for i := 0; i < 12; i++ {
		output := "已写入合成结果 " + strconv.Itoa(i)
		if i == 0 {
			output = strings.Repeat("结😀", 10000)
		}
		f.tool(t, f.w, fmt.Sprintf("call-%d", i), &output, toolresult.ToolCompleted)
	}
	f.monitor(t)
	raw := f.request(t, "GET", "/api/v1/activity", nil, 200, &list)
	if len(list.Activities) != 1 || list.Activities[0].SessionID != f.sid || len(list.Activities[0].Details.Actions) != 10 || list.Activities[0].Details.NextCursor == "" || !list.Activities[0].Details.ActionsLazy || list.Activities[0].Details.ActionCount != 12 || bytes.Contains(raw, []byte(`"report"`)) || bytes.Contains(raw, []byte("private-secret-test")) {
		t.Fatalf("bad list %s", raw)
	}
	var caps map[string]any
	f.request(t, "GET", "/api/v1/sessions/capabilities", nil, 200, &caps)
	if caps["activityFeed"] != true {
		t.Fatal(caps)
	}
	f.request(t, "GET", "/api/v1/sessions/"+f.sid+"/work", nil, 404, nil)
	path := "/api/v1/activity/" + f.w.ID + "/actions"
	var page server.ActivityPage
	f.request(t, "GET", path+"?limit=5", nil, 200, &page)
	if len(page.Actions) != 5 || page.NextCursor == "" || page.Actions[0].Index >= page.Actions[4].Index {
		t.Fatal(page)
	}
	seen := map[string]bool{}
	for {
		for _, a := range page.Actions {
			if seen[a.ID] {
				t.Fatal("duplicate page step", a.ID)
			}
			seen[a.ID] = true
		}
		if page.NextCursor == "" {
			break
		}
		cursor := page.NextCursor
		page = server.ActivityPage{}
		f.request(t, "GET", path+"?limit=5&cursor="+url.QueryEscape(cursor), nil, 200, &page)
	}
	if len(seen) != 12 {
		t.Fatal(len(seen))
	}
	var mismatch server.HTTPError
	f.request(t, "GET", path+"?baseSeq=99999", nil, 409, &mismatch)
	if mismatch.Code != "activity_refresh_required" || mismatch.Error == "" {
		t.Fatal(mismatch)
	}
	aid := transaction.ToolIdentity(f.w.ID, "call-0", 1)
	reportPath := path + "/" + aid
	var report server.ActivityReport
	f.request(t, "GET", reportPath, nil, 200, &report)
	if len([]rune(report.Text)) > 400 || report.NextCursor != "" || strings.Contains(report.Text, "private-secret-test") || !strings.Contains(report.Text, "report.md") {
		t.Fatal("unbounded or unsafe report", report)
	}
	// The report API also supports paginating stored Markdown by Unicode scalar.
	_, err := f.s.Pool.ExecContext(f.ctx, "UPDATE activity_actions SET report=? WHERE action_id=?", strings.Repeat("结😀", 10000), aid)
	sqltest.Require(t, err)
	f.request(t, "GET", reportPath, nil, 200, &report)
	if len([]rune(report.Text)) != 16000 || report.NextCursor == "" {
		t.Fatal("report chunk/redaction", len([]rune(report.Text)))
	}
	urlNext := reportPath + "?cursor=" + url.QueryEscape(report.NextCursor) + "&baseSeq=" + strconv.FormatInt(report.ActionsBaseSeq, 10)
	report = server.ActivityReport{}
	f.request(t, "GET", urlNext, nil, 200, &report)
	if len([]rune(report.Text)) != 4000 || report.NextCursor != "" {
		t.Fatal(len([]rune(report.Text)), report.NextCursor)
	}
	f.request(t, "GET", reportPath+"?baseSeq=99999", nil, 409, nil)
	sqltest.Require(t, f.s.Finish(f.ctx, f.w, "成果已保存", ""))
	f.monitor(t)
	var detail server.ActivityRecord
	f.request(t, "GET", "/api/v1/activity/"+f.w.ID, nil, 200, &detail)
	if detail.Status != "completed" || detail.Details.Thread.FinishStatus != "success" || detail.Details.Thread.FinishMessage != "成果已保存" {
		t.Fatal(detail)
	}
}

func TestActivityHTTPSSEStopChildAndStaleMonitor(t *testing.T) {
	f := newActivityHTTP(t)
	child, err := sqltest.SubmitDelegation(f.s, f.ctx, f.w, workdata.Submission{ID: recorderr.NewID(), SessionID: f.sid, ParentID: f.w.ID, Kind: "subagent", Text: "读取资料", DelegationTitle: "核对资料来源"})
	sqltest.Require(t, err)
	child = sqltest.ClaimDelegationFixture(t, f.s, f.ctx, child.ID)
	f.tool(t, child, "child-running", nil, "")
	f.tool(t, f.w, "root-running", nil, "")
	f.monitor(t)
	ctx, cancel := context.WithTimeout(f.ctx, 8*time.Second)
	defer cancel()
	next, disconnect := f.panelStream(t, 0)
	first := next("activity.updated")
	disconnect()
	if first.ActionsBaseSeq != 0 || len(first.Sections) != 2 || first.Sections[0].Title != "主任务" || first.Sections[1].Title != "子任务 01 · 核对资料来源" || first.Sections[1].Order != 1 || len(first.ActionsUpdate) != 4 {
		t.Fatal(first)
	}
	for _, action := range first.ActionsUpdate {
		if action.SectionKey == child.ID && action.SectionTitle != "子任务 01 · 核对资料来源" {
			t.Fatal(action)
		}
	}
	output := "返回一个结果"
	f.tool(t, child, "child-running", &output, toolresult.ToolCompleted)
	pending, err := f.s.ClaimActivityMonitor(ctx, time.Minute)
	sqltest.Require(t, err)
	next, disconnect = f.panelStream(t, first.Seq)
	delta := next("activity.updated")
	disconnect()
	if delta.ActionsBaseSeq != first.Seq || len(delta.ActionsUpdate) != 1 || delta.ActionsUpdate[0].Status != "success" {
		t.Fatal(delta)
	}
	var stopped server.ActivityRecord
	f.request(t, "POST", "/api/v1/activity/"+f.w.ID+"/status", map[string]string{"status": "stop"}, 200, &stopped)
	if stopped.Details.Thread.FinishStatus != "cancelled" || stopped.Status != "completed" {
		t.Fatal(stopped)
	}
	err = f.s.FinishActivityMonitor(ctx, pending, &activitydata.Summary{Header: activitydata.Header{Title: "stale title"}})
	if !errors.Is(err, recorderr.ErrConflict) {
		t.Fatal("stale model overwrote stop", err)
	}
	var report server.ActivityReport
	f.request(t, "GET", "/api/v1/activity/"+f.w.ID+"/actions/"+transaction.ToolIdentity(f.w.ID, "root-running", 1), nil, 200, &report)
	if report.Action.Status != "failed" {
		t.Fatal(report)
	}
	if err = sqltest.CommitFixture(f.s, ctx, child, json.RawMessage(`{"version":1}`)); !errors.Is(err, job.ErrLease) {
		t.Fatal("stopped child wrote", err)
	}
	r, err := http.NewRequestWithContext(ctx, "GET", f.app.URL+"/api/v1/activity/events", nil)
	sqltest.Require(t, err)
	r.Header.Set("Last-Event-ID", "99999999")
	res, err := f.app.Client().Do(r)
	sqltest.Require(t, err)
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != 409 || !bytes.Contains(body, []byte(`"code":"activity_refresh_required"`)) {
		t.Fatal(res.Status, string(body))
	}
}

func TestActivityHTTPMonitorSummarizesEvidenceWithoutExecutingTools(t *testing.T) {
	f := newActivityHTTP(t)
	failed := "permission denied"
	f.tool(t, f.w, "bad-tool", &failed, toolresult.ToolFailed)
	sqltest.Require(t, f.s.Finish(f.ctx, f.w, "请先批准访问，然后我再继续。", ""))
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Role, Content string }
			Tools    []json.RawMessage
		}
		sqltest.Require(t, sqltest.DecodeModelFixture(r.Body, &req))
		text := req.Messages[len(req.Messages)-1].Content
		if len(req.Tools) > 0 || strings.Contains(text, "private-secret-test") || strings.Contains(text, f.w.ID) {
			t.Error("unsafe monitor context", text)
		}
		var input activitydata.Input
		sqltest.Require(t, json.Unmarshal([]byte(text), &input))
		var response any
		switch {
		case input.Status != "":
			response = activitydata.Header{Title: "检查资料权限", Subtitle: "已请求访问许可", StatusTitle: "等待授权"}
		case len(input.Steps) == 1:
			if !strings.Contains(text, "permission denied") || input.Steps[0].Status != "failed" {
				t.Error("missing failure evidence", text)
			}
			response = map[string]any{"actions": []activitydata.ActionText{{Index: input.Steps[0].Index, Title: "写入遭拒绝", Subtitle: "缺少所需权限", Report: "写入返回权限错误，等待审批。"}}}
		case input.FinishStatus == "success":
			response = activitydata.Finish{Status: "success", Message: "写入被拒绝，需要先批准访问。"}
		default:
			t.Errorf("unexpected observation %s", text)
		}
		body, _ := json.Marshal(response)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": string(body)}}}})
	}))
	defer provider.Close()
	f.rt = sqltest.NewRuntime(f.s, inference.Config{Endpoint: provider.URL, Model: "monitor"}, nil, nil, nil, nil)
	for range 3 {
		sqltest.Require(t, f.rt.MonitorActivityOnce(f.ctx, func(context.Context, string) (string, error) { return "monitor", nil }))
	}
	var detail server.ActivityRecord
	f.request(t, "GET", "/api/v1/activity/"+f.w.ID, nil, 200, &detail)
	if detail.Title != "检查资料权限" || detail.Details.Thread.FinishMessage != "写入被拒绝，需要先批准访问。" || detail.Details.Thread.FinishStatus != "success" || detail.Details.Actions[0].Status != "failed" {
		t.Fatal(detail)
	}
	var report server.ActivityReport
	f.request(t, "GET", "/api/v1/activity/"+f.w.ID+"/actions/"+transaction.ToolIdentity(f.w.ID, "bad-tool", 1), nil, 200, &report)
	if !strings.Contains(report.Text, "permission denied") || !strings.Contains(report.Text, "report.md") {
		t.Fatal("short receipt was replaced", report)
	}
	messages, err := f.s.Messages(f.ctx, f.sid, 100)
	sqltest.Require(t, err)
	if len(messages) != 2 {
		t.Fatal("monitor wrote chat messages", messages)
	}
}

func TestActivityHTTPCompletedParentStopSuppressesContinuation(t *testing.T) {
	f := newActivityHTTP(t)
	child, err := sqltest.SubmitDelegation(f.s, f.ctx, f.w, workdata.Submission{ID: recorderr.NewID(), SessionID: f.sid, ParentID: f.w.ID, Kind: "subagent", Text: "后台核对"})
	sqltest.Require(t, err)
	child = sqltest.ClaimDelegationFixture(t, f.s, f.ctx, child.ID)
	f.tool(t, child, "inflight", nil, "")
	sqltest.Require(t, f.s.Finish(f.ctx, f.w, "已交给子助理处理。", ""))
	f.monitor(t)
	var stopped server.ActivityRecord
	f.request(t, "POST", "/api/v1/activity/"+f.w.ID+"/status", map[string]string{"status": "stop"}, 200, &stopped)
	if stopped.Status != "completed" || stopped.Details.Thread.FinishStatus != "cancelled" {
		t.Fatal(stopped)
	}
	var count int
	sqltest.Require(t, f.s.Pool.QueryRowContext(f.ctx, `SELECT count(*) FROM work_items WHERE parent_work_id=?1 AND metadata_json->>'delegationContinuation'='true'`, f.w.ID).Scan(&count))
	if count != 0 {
		t.Fatal("stop queued a new main continuation", count)
	}
	f.request(t, "POST", "/api/v1/activity/"+f.w.ID+"/status", map[string]string{"status": "stop"}, 200, nil)
}

func TestActivityHTTPContinuationStaysInMainSection(t *testing.T) {
	f := newActivityHTTP(t)
	child, err := sqltest.SubmitDelegation(f.s, f.ctx, f.w, workdata.Submission{ID: recorderr.NewID(), SessionID: f.sid, ParentID: f.w.ID, Kind: "subagent", Text: "核对"})
	sqltest.Require(t, err)
	child = sqltest.ClaimDelegationFixture(t, f.s, f.ctx, child.ID)
	sqltest.Require(t, f.s.Finish(f.ctx, f.w, "等待后台结果。", ""))
	sqltest.Require(t, f.s.Finish(f.ctx, child, "材料已核对。", ""))
	continuation, err := f.s.Claim(f.ctx, "activity-continuation", time.Minute)
	sqltest.Require(t, err)
	if !continuation.DelegationContinuation {
		t.Fatal(continuation)
	}
	f.tool(t, continuation, "final-write", nil, "")
	f.monitor(t)
	var detail server.ActivityRecord
	f.request(t, "GET", "/api/v1/activity/"+f.w.ID, nil, 200, &detail)
	if len(detail.Details.Sections) != 2 || detail.Status != "running" || detail.Details.Sections[0].Status != "running" {
		t.Fatal(detail)
	}
	var action server.ActivityAction
	for _, a := range detail.Details.Actions {
		if a.ID == transaction.ToolIdentity(continuation.ID, "final-write", 1) {
			action = a
		}
	}
	if action.SectionKey != f.w.ID || action.SectionOrder != 0 {
		t.Fatal(action)
	}
	out := "最终结果写入完成。"
	f.tool(t, continuation, "final-write", &out, toolresult.ToolCompleted)
	sqltest.Require(t, f.s.Finish(f.ctx, continuation, "最终核对报告已就绪。", ""))
	f.monitor(t)
	f.request(t, "GET", "/api/v1/activity/"+f.w.ID, nil, 200, &detail)
	if detail.Status != "completed" || detail.Details.Thread.FinishMessage != "最终核对报告已就绪。" {
		t.Fatal(detail)
	}
	var report server.ActivityReport
	f.request(t, "GET", "/api/v1/activity/"+f.w.ID+"/actions/"+action.ID, nil, 200, &report)
	if report.Action.Seq != action.Seq || report.Action.Index != action.Index {
		t.Fatal("action identity changed", action, report.Action)
	}
}

func TestActivityHTTPProjectionWhileMonitorModelBlocked(t *testing.T) {
	f := newActivityHTTP(t)
	f.tool(t, f.w, "live", nil, "")
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"{\"title\":\"正在写入\"}"}}]}`)
	}))
	defer provider.Close()
	defer close(release)
	f.rt = sqltest.NewRuntime(f.s, inference.Config{Endpoint: provider.URL, Model: "monitor"}, nil, nil, nil, nil)
	ctx, cancel := context.WithCancel(f.ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.rt.RunActivityMonitor(ctx, func(context.Context, string) (string, error) { return "monitor", nil })
	}()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("monitor did not stop")
		}
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("monitor did not start")
	}
	result := "now complete"
	f.tool(t, f.w, "live", &result, toolresult.ToolCompleted)
	deadline := time.Now().Add(4 * time.Second)
	for {
		var report server.ActivityReport
		f.request(t, "GET", "/api/v1/activity/"+f.w.ID+"/actions/"+transaction.ToolIdentity(f.w.ID, "live", 1), nil, 200, &report)
		if report.Action.Status == "success" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("model blocked durable progress", report)
		}
		time.Sleep(40 * time.Millisecond)
	}
}

func TestActivityHTTPFailureAndReportErrors(t *testing.T) {
	f := newActivityHTTP(t)
	f.tool(t, f.w, "no-output", nil, "")
	sqltest.Require(t, f.s.Finish(f.ctx, f.w, "", "fixture execution failed"))
	f.monitor(t)
	var detail server.ActivityRecord
	f.request(t, "GET", "/api/v1/activity/"+f.w.ID, nil, 200, &detail)
	if detail.Details.Thread.FinishStatus != "failed" || detail.Details.Actions[0].Status != "failed" {
		t.Fatal(detail)
	}
	f.request(t, "GET", "/api/v1/activity/missing/actions", nil, 404, nil)
	f.request(t, "GET", "/api/v1/activity/missing/actions/"+detail.Details.Actions[0].ID, nil, 404, nil)
	f.request(t, "GET", "/api/v1/activity/"+f.w.ID+"/actions/missing", nil, 404, nil)
	f.request(t, "GET", "/api/v1/activity/"+f.w.ID+"/actions/"+detail.Details.Actions[0].ID+"?baseSeq=9999", nil, 409, nil)
}

// Retiring the HTTP surface must neither cancel work nor expose runtime rows
// through a redirect, method fallback, or SPA response.
func TestActivityHTTPWorkRoutesRemovedWithoutCompatibility(t *testing.T) {
	f := newActivityHTTP(t)
	for _, path := range []string{"/api/v1/sessions/" + f.sid + "/work", "/api/v1/work/" + f.w.ID + "/cancel"} {
		for _, method := range []string{"GET", "POST", "DELETE"} {
			raw := f.request(t, method, path, nil, 404, nil)
			if bytes.Contains(bytes.ToLower(raw), []byte("<html")) || bytes.Contains(raw, []byte(f.w.ID)) {
				t.Fatalf("unexpected removed route response: %s", raw)
			}
		}
	}
	items, err := f.s.Work(f.ctx, f.sid)
	sqltest.Require(t, err)
	if len(items) != 1 || items[0].ID != f.w.ID || items[0].State != "running" {
		t.Fatal("removed HTTP endpoint changed runtime", items)
	}
	output := "result preserved"
	f.tool(t, f.w, "still-live", &output, toolresult.ToolCompleted)
	f.monitor(t)
	var detail server.ActivityRecord
	f.request(t, "GET", "/api/v1/activity/"+f.w.ID, nil, 200, &detail)
	if detail.Status != "running" || len(detail.Details.Actions) != 1 {
		t.Fatal(detail)
	}
	f.request(t, "POST", "/api/v1/activity/"+f.w.ID+"/status", map[string]string{"status": "stop"}, 200, &detail)
	if detail.Details.Thread.FinishStatus != "cancelled" {
		t.Fatal(detail)
	}
}

func TestStopBeforeFirstTool(t *testing.T) {
	f := newActivityHTTP(t)
	var stopped server.ActivityRecord
	f.request(t, "POST", "/api/v1/activity/"+f.w.ID+"/status", map[string]string{"status": "stop"}, 200, &stopped)
	if stopped.Details.Thread.FinishStatus != "cancelled" {
		t.Fatal(stopped)
	}
}

func TestStopInputDoesNotCancelQualifiedMessage(t *testing.T) {
	f := newActivityHTTP(t)
	for _, tc := range []struct{ text, state string }{{"停止用旧的图，改用新的", "running"}, {"停止！", "cancelled"}} {
		id := recorderr.NewID()
		for range 2 {
			w, err := f.s.SubmitWorkInput(f.ctx, f.sid, f.w.ID, id, tc.text)
			sqltest.Require(t, err)
			if w.State != tc.state {
				t.Fatal(w.State)
			}
		}
	}
}
