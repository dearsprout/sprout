package permissions_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/capabilities/browser"
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestBrowserApprovalSurvivesParkingAndConsumesOnce(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Scoped approval"})
	sqltest.Require(t, err)
	other, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Other session"})
	sqltest.Require(t, err)
	queued, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "Open a relevant public page"})
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, queued.ID))
	work, err := s.Claim(ctx, "approval-first", time.Minute)
	sqltest.Require(t, err)
	if work.ID != queued.ID {
		t.Fatalf("claimed %s, want %s", work.ID, queued.ID)
	}
	const origin = "https://approval-fixture.example"
	action := permissions.Action{Key: "1:open", Navigation: true, Name: "browser.manage_windows", WindowID: recorderr.NewID(), Origin: origin, Summary: "访问网站 " + origin,
		Digest: sha256.Sum256([]byte("unexposed-query-token"))}
	outcome, err := sqltest.Authorize(ctx, s, work, action)
	sqltest.Require(t, err)
	if outcome != permissions.AskUser {
		t.Fatalf("new host authorization = %v", outcome)
	}
	parked, err := s.WorkByID(ctx, session.ID, work.ID)
	sqltest.Require(t, err)
	if parked.State != "queued" || parked.Owner != "" || parked.WaitingApprovalID == "" {
		t.Fatalf("approval kept a worker lease: %+v", parked)
	}
	status, err := s.AssistantStatus(ctx, session.ID)
	sqltest.Require(t, err)
	if status.Status != activitydata.AssistantAwaitingApproval || status.WaitingApprovalID != parked.WaitingApprovalID ||
		status.AwaitingApprovalCount != 1 || status.QueuedCount != 0 {
		t.Fatalf("assistant status while parked: %+v", status)
	}
	unrelated, err := s.Submit(ctx, workdata.Submission{SessionID: other.ID, Text: "Unrelated"})
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, unrelated.ID))
	available, err := s.Claim(ctx, "approval-independent", time.Minute)
	sqltest.Require(t, err)
	if available.ID != unrelated.ID {
		t.Fatalf("approval blocked another session, claimed %s", available.ID)
	}
	sqltest.Require(t, s.Finish(ctx, available, "Independent work finished.", ""))
	list, err := s.Approvals(ctx, session.ID, "", 30)
	sqltest.Require(t, err)
	if len(list.Pending) != 1 || len(list.Recent) != 0 || list.Pending[0].Origin != origin ||
		!slices.Equal(list.Pending[0].AllowedDecisions, permissions.Decisions(permissions.Websites, "browser.manage_windows#navigation")) {
		t.Fatalf("pending approval = %+v", list)
	}
	approval := list.Pending[0]
	view, err := json.Marshal(approval)
	sqltest.Require(t, err)
	if strings.Contains(string(view), "unexposed-query-token") {
		t.Fatal("approval response included private arguments")
	}
	decision := permissions.Decision{SessionID: other.ID, Revision: approval.Revision, Decision: permissions.AllowOnce}
	if _, err := s.DecideApproval(ctx, approval.ID, decision); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("cross-session decision: %v", err)
	}
	decision.SessionID = session.ID
	var group sync.WaitGroup
	outcomes := make(chan error, 2)
	for range 2 {
		group.Go(func() {
			_, err := s.DecideApproval(ctx, approval.ID, decision)
			outcomes <- err
		})
	}
	group.Wait()
	close(outcomes)
	var allowed, conflicted int
	for err := range outcomes {
		switch {
		case err == nil:
			allowed++
		case errors.Is(err, recorderr.ErrConflict):
			conflicted++
		default:
			t.Fatal(err)
		}
	}
	if allowed != 2 || conflicted != 0 {
		t.Fatalf("decision race = allowed:%d conflict:%d", allowed, conflicted)
	}
	contradictory := decision
	contradictory.Decision = permissions.Deny
	if _, err := s.DecideApproval(ctx, approval.ID, contradictory); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("contradictory decision: %v", err)
	}
	resumed, err := s.Claim(ctx, "approval-resume", time.Minute)
	sqltest.Require(t, err)
	if resumed.ID != work.ID || resumed.Generation <= work.Generation {
		t.Fatalf("parked work did not receive a fresh lease: %+v", resumed)
	}
	change := action
	change.Digest = sha256.Sum256([]byte("changed"))
	outcome, err = sqltest.Authorize(ctx, s, resumed, change)
	sqltest.Require(t, err)
	if outcome != permissions.Deny {
		t.Fatal("changed action used the previous approval")
	}
	outcome, err = sqltest.Authorize(ctx, s, resumed, action)
	sqltest.Require(t, err)
	if outcome != permissions.Allow {
		t.Fatalf("approved action did not resume: %v", outcome)
	}
	inFlight, err := s.WorkByID(ctx, session.ID, work.ID)
	sqltest.Require(t, err)
	if f := inFlight.Resume.Cursor.InFlight; f == nil || f.ID != "fixture" {
		t.Fatal("missing dispatch intent", f)
	}
	outcome, err = sqltest.Authorize(ctx, s, resumed, action)
	sqltest.Require(t, err)
	if outcome != permissions.Deny {
		t.Fatal("approval permitted a duplicate dispatch")
	}
	permissionsView, err := s.PermissionInventory(ctx, permissions.Websites)
	sqltest.Require(t, err)
	if !slices.ContainsFunc(permissionsView.Entries, func(entry permissions.Entry) bool {
		return entry.ID == approval.ScopeID && entry.Title == origin && !entry.Familiar && entry.Mode == ""
	}) {
		t.Fatalf("once approval leaked a long-lived grant: %+v", permissionsView)
	}

	observation := action
	observation.Key, observation.Name, observation.Observe = "2:observe", "browser.observe", true
	outcome, err = sqltest.Authorize(ctx, s, resumed, observation)
	sqltest.Require(t, err)
	if outcome != permissions.Allow {
		t.Fatal("the approved window lost its read grant")
	}
	// A window read grant does not allow sensitive actions.
	action.Key, action.Name, action.Sensitive = "2:type", "browser.act", true
	action.Digest = sha256.Sum256([]byte("sensitive-input"))
	outcome, err = sqltest.Authorize(ctx, s, resumed, action)
	sqltest.Require(t, err)
	if outcome != permissions.AskUser {
		t.Fatal("familiarity bypassed approval for browser input")
	}
	list, err = s.Approvals(ctx, session.ID, "", 30)
	sqltest.Require(t, err)
	if len(list.Pending) != 1 || len(list.Recent) != 1 || list.Recent[0].Status != permissions.Consumed {
		t.Fatalf("expected pending and consumed snapshots: %+v", list)
	}
	if err := s.ResetPermissionPolicy(ctx, permissionsView.Revision+1); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("stale reset: %v", err)
	}
	sqltest.Require(t, s.ResetPermissionPolicy(ctx, permissionsView.Revision))
	list, err = s.Approvals(ctx, session.ID, "", 30)
	sqltest.Require(t, err)
	if len(list.Pending) != 0 || len(list.Recent) != 2 || list.Recent[0].Status != permissions.Revoked {
		t.Fatalf("reset discarded history or left approvals actionable: %+v", list)
	}
	resumed, err = s.Claim(ctx, "approval-revoked", time.Minute)
	sqltest.Require(t, err)
	outcome, err = sqltest.Authorize(ctx, s, resumed, action)
	sqltest.Require(t, err)
	if outcome != permissions.Deny {
		t.Fatal("reset permitted an unconsumed approval")
	}
	observation.Key = "3:observe"
	outcome, err = sqltest.Authorize(ctx, s, resumed, observation)
	sqltest.Require(t, err)
	if outcome != permissions.AskUser {
		t.Fatal("reset left the existing window authorized")
	}
	list, err = s.Approvals(ctx, session.ID, "", 30)
	sqltest.Require(t, err)
	if len(list.Pending) != 1 {
		t.Fatalf("expected a fresh observation approval after reset: %+v", list)
	}
	_, err = s.DecideApproval(ctx, list.Pending[0].ID,
		permissions.Decision{SessionID: session.ID, Revision: list.Pending[0].Revision, Decision: permissions.Deny})
	sqltest.Require(t, err)
	resumed, err = s.Claim(ctx, "approval-observation-denied", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, s.Finish(ctx, resumed, "The request was not approved.", ""))
	otherList, err := s.Approvals(ctx, other.ID, "", 30)
	sqltest.Require(t, err)
	if len(otherList.Pending) != 0 || len(otherList.Recent) != 0 {
		t.Fatalf("approval leaked to another session: %+v", otherList)
	}
}

func TestBrowserOpenDoesNotRepeatDeniedConsent(t *testing.T) {
	s, ctx := sqltest.Database(t)
	setLevel(t, s, ctx, permissions.LevelAsk)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Browser refusal"})
	sqltest.Require(t, err)
	queued, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "Find the public reading site"})
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, queued.ID))
	work, err := s.Claim(ctx, "denied-browser-open", time.Minute)
	sqltest.Require(t, err)
	manager := browser.New(ctx, s, &sqltest.BrowserFixture{})
	registry := toolspkg.New(s, nil, nil, nil, manager, nil)
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"url":"https://no-repeat.example/reading","action":"open"}`, ID: "first", Name: "browser.manage_windows"}}
	first, described, err := registry.ApprovalFor(ctx, work, 1, call)
	sqltest.Require(t, err)
	if !described {
		t.Fatal("browser tool did not require approval")
	}
	result, err := sqltest.Authorize(ctx, s, work, first)
	sqltest.Require(t, err)
	if result != permissions.AskUser {
		t.Fatalf("first action authorized as %v", result)
	}
	list, err := s.Approvals(ctx, session.ID, "", 10)
	sqltest.Require(t, err)
	if len(list.Pending) != 1 {
		t.Fatalf("no pending approval for the original action: %+v", list)
	}
	approval := list.Pending[0]
	_, err = s.DecideApproval(ctx, approval.ID, permissions.Decision{SessionID: session.ID, Revision: approval.Revision, Decision: permissions.Deny})
	sqltest.Require(t, err)
	work, err = s.Claim(ctx, "denied-browser-open", time.Minute)
	sqltest.Require(t, err)
	call.ID = "retry"
	second, described, err := registry.ApprovalFor(ctx, work, 2, call)
	sqltest.Require(t, err)
	if !described || second.Digest == first.Digest || second.WindowID == first.WindowID {
		t.Fatal("fixture did not change the dispatch binding")
	}
	result, err = sqltest.Authorize(ctx, s, work, second)
	sqltest.Require(t, err)
	if result != permissions.Deny {
		t.Fatalf("second action reopened a refused request: %v", result)
	}
	sqltest.Require(t, s.Finish(ctx, work, "The browser request was declined.", ""))
}

func TestBrowserApprovalRulesAndExpiry(t *testing.T) {
	s, ctx := sqltest.Database(t)
	setLevel(t, s, ctx, permissions.LevelAsk)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Website rules"})
	sqltest.Require(t, err)
	queued, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "Open https://rules.example"})
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, queued.ID))
	work, err := s.Claim(ctx, "website-rule", time.Minute)
	sqltest.Require(t, err)
	if work.ID != queued.ID {
		t.Fatalf("claimed %s, want %s", work.ID, queued.ID)
	}
	const origin = "https://rules.example"
	// User-named URLs no longer grant access by themselves. This test starts
	// with an explicit persistent allow, then exercises denial and expiry.
	_, err = s.Pool.ExecContext(ctx, `INSERT INTO permission_sites(origin,site_id,mode) VALUES(?1,?2,'allow')`, origin, permissions.SiteID(origin))
	sqltest.Require(t, err)
	action := permissions.Action{Key: "1:open", Navigation: true, Name: "browser.manage_windows", WindowID: recorderr.NewID(), Origin: origin, Summary: "访问网站 " + origin,
		UserNamedSite: true, Digest: sha256.Sum256([]byte("visit-rules-example"))}
	check := func(w workdata.Work, want permissions.Result) {
		t.Helper()
		actual, err := sqltest.Authorize(ctx, s, w, action)
		sqltest.Require(t, err)
		if actual != want {
			t.Fatalf("action %s outcome %v, want %v", action.Key, actual, want)
		}
	}
	check(work, permissions.Allow)
	setRule := func(mode string) {
		t.Helper()
		snapshot, err := s.PermissionSnapshot(ctx)
		sqltest.Require(t, err)
		sqltest.Require(t, s.SetWebsitePermission(ctx, permissions.SiteID(origin), permissions.RuleChange{Revision: snapshot.Revision, Mode: mode}))
	}
	setRule(permissions.Deny)
	action.Key, action.Observe = "2:observe", true
	check(work, permissions.Deny)
	setRule(permissions.Allow)
	action.Key, action.Name, action.Sensitive, action.Observe = "3:click", "browser.act", true, false
	action.Digest = sha256.Sum256([]byte("click-fixture"))
	check(work, permissions.AskUser)
	list, err := s.Approvals(ctx, session.ID, "", 10)
	sqltest.Require(t, err)
	if len(list.Pending) != 1 {
		t.Fatalf("sensitive approval = %+v", list)
	}
	item := list.Pending[0]
	expiresAt := time.Now().Add(-time.Second)
	err = s.Write(ctx, func(tx *common.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE approvals SET expires_at=?2 WHERE approval_id=?1`, item.ID, common.TimeBind(expiresAt)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE work_executions SET approval_expires_at=?2 WHERE approval_id=?1`, item.ID, common.TimeBind(expiresAt))
		return err
	})
	sqltest.Require(t, err)
	_, err = s.DecideApproval(ctx, item.ID, permissions.Decision{SessionID: session.ID, Revision: item.Revision, Decision: permissions.AllowOnce})
	if !errors.Is(err, recorderr.ErrConflict) {
		t.Fatalf("expired decision = %v", err)
	}
	work, err = s.Claim(ctx, "website-expired", time.Minute)
	sqltest.Require(t, err)
	if work.ID != queued.ID {
		t.Fatalf("expired approval did not release work, claimed %s", work.ID)
	}
	expiredAction := action
	action.Key = "4:click-retry"
	action.Digest = sha256.Sum256([]byte("new-reference"))
	check(work, permissions.Deny)
	action = expiredAction
	action.Digest = sha256.Sum256([]byte("later-window-revision"))
	check(work, permissions.Deny)
	list, err = s.Approvals(ctx, session.ID, "", 10)
	sqltest.Require(t, err)
	if len(list.Pending) != 0 || len(list.Recent) != 1 || list.Recent[0].Status != permissions.Expired {
		t.Fatalf("expiry not persisted: %+v", list)
	}
	setRule(permissions.Default)
	sqltest.Require(t, s.Finish(ctx, work, "The approval expired.", ""))
}

type approvalBrowserFixture struct {
	sqltest.BrowserFixture
	launched atomic.Int32
}

func (f *approvalBrowserFixture) Launch(context.Context) (browsercontract.Engine, error) {
	f.launched.Add(1)
	return f, nil
}

func TestBrowserApprovalResumesModelAfterWorkerRestart(t *testing.T) {
	s, ctx := sqltest.Database(t)
	snapshot, err := s.PermissionSnapshot(ctx)
	sqltest.Require(t, err)
	sqltest.Require(t, s.SetPermissionDefaults(ctx, permissions.DefaultsChange{Revision: snapshot.Revision, Level: permissions.LevelAsk, Websites: permissions.AskAlways}))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if current, err := s.PermissionSnapshot(ctx); err == nil {
			_ = s.ResetPermissionPolicy(ctx, current.Revision)
		}
	})
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Browser approval fixture"})
	sqltest.Require(t, err)
	other, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "Other approval fixture"})
	sqltest.Require(t, err)
	var replies atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []struct{ Role, Content string }
		}
		if err := sqltest.DecodeModelFixture(r.Body, &request); err != nil || len(request.Messages) == 0 {
			http.Error(w, "bad fixture request", 400)
			return
		}
		last := request.Messages[len(request.Messages)-1]
		switch {
		case last.Role != "tool":
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"load","type":"function","function":{"name":"tool__load","arguments":"{\"paths\":[\"browser\"]}"}}]}}]}`)
		case !strings.HasPrefix(last.Content, "Loaded "):
			replies.Add(1)
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"The approved page is open."}}]}`)
		default:
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"open","type":"function","function":{"name":"browser.manage_windows","arguments":"{\"action\":\"open\",\"url\":\"https://approved.example/reading?private=secret\"}"}}]}}]}`)
		}
	}))
	defer model.Close()
	fixture := &approvalBrowserFixture{}
	browserCtx, closeBrowser := context.WithCancel(ctx)
	manager := browser.New(browserCtx, s, fixture)
	defer func() { closeBrowser(); manager.Wait() }()
	newWorker := func() func() {
		workerCtx, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		runtime := sqltest.NewRuntime(s, inference.Config{Endpoint: model.URL, Model: "test"}, nil, nil, manager, nil)
		go func() { done <- runtime.Run(workerCtx) }()
		return func() { cancel(); sqltest.Require(t, <-done) }
	}
	queued, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Model: "test", Text: "Open https://approved.example/reading"})
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, queued.ID))
	stopFirst := newWorker()
	var pending permissions.Approval
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		list, err := s.Approvals(ctx, session.ID, "", 10)
		sqltest.Require(t, err)
		if len(list.Pending) == 1 {
			pending = list.Pending[0]
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	stopFirst()
	if pending.ID == "" || pending.Origin != "https://approved.example" || fixture.launched.Load() != 0 || replies.Load() != 0 {
		t.Fatalf("assistant did not stop before approval: %+v, launches=%d replies=%d", pending, fixture.launched.Load(), replies.Load())
	}
	api := sqltest.NewSecurityHTTP(s, server.Config{Browser: manager})
	decide := func(scope string, want int) {
		t.Helper()
		data := fmt.Sprintf(`{"sessionId":%q,"revision":%d,"decision":"allow_once"}`, scope, pending.Revision)
		req := httptest.NewRequestWithContext(ctx, "POST", "http://localhost/api/v1/approvals/"+pending.ID+"/decision", strings.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		api.ServeHTTP(response, req)
		if response.Code != want {
			t.Fatalf("decision status %d, want %d: %s", response.Code, want, response.Body.String())
		}
	}
	decide(other.ID, http.StatusNotFound)
	decide(session.ID, http.StatusOK)
	decide(session.ID, http.StatusOK)
	stopSecond := newWorker()
	defer stopSecond()
	var finished workdata.Work
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		finished, err = s.WorkByID(ctx, session.ID, queued.ID)
		sqltest.Require(t, err)
		if finished.State == "completed" || finished.State == "failed" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if finished.State != "completed" || fixture.launched.Load() != 1 || replies.Load() != 1 {
		t.Fatalf("model did not resume exactly once: %+v, launches=%d replies=%d", finished, fixture.launched.Load(), replies.Load())
	}
	events, err := s.Events(ctx, session.ID, 0, 100)
	sqltest.Require(t, err)
	var revisions []permissions.ApprovalStatus
	for _, event := range events {
		if event.Type != "approval.updated" {
			continue
		}
		if strings.Contains(string(event.Data), "private=secret") {
			t.Fatal("approval event exposed the URL query")
		}
		var item permissions.Approval
		sqltest.Require(t, json.Unmarshal(event.Data, &item))
		revisions = append(revisions, item.Status)
	}
	if !slices.Equal(revisions, []permissions.ApprovalStatus{permissions.Pending, permissions.Approved, permissions.Consumed}) {
		t.Fatalf("approval SSE states %v", revisions)
	}
}

func TestApprovalBeforeSameTimestamp(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	w, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "fixture"})
	sqltest.Require(t, err)
	for _, id := range []string{"03", "05", "01", "04", "02"} {
		_, err = s.Pool.ExecContext(ctx, `INSERT INTO approvals(approval_id,session_id,work_id,action_key,action_sha256,action_name,origin,summary,status,created_at,expires_at,category,scope_id)
 VALUES(?1,?2,?3,?1,lower(hex(zeroblob(32))),'process.exec','local','ls','denied','2026-01-01 00:00:00',utc_now(),'exec','exec')`, id, session.ID, w.ID)
		sqltest.Require(t, err)
	}
	for _, sid := range []string{"", session.ID} {
		var ids []string
		cursor := ""
		for _, want := range []string{"04", "02", ""} {
			page, err := s.Approvals(ctx, sid, cursor, 2)
			sqltest.Require(t, err)
			if page.NextCursor != want {
				t.Fatalf("before %q: %+v", cursor, page)
			}
			for _, a := range page.Recent {
				ids = append(ids, a.ID)
			}
			cursor = page.NextCursor
		}
		if !slices.Equal(ids, []string{"05", "04", "03", "02", "01"}) {
			t.Fatal(ids)
		}
	}
}
