package chromium

import (
	"bytes"
	"context"
	"encoding/json"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/exec/snapshots"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/capabilities/browser"
	bc "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/security/approval"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func TestForegroundWindowLifecycle(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM")
	}
	var requests, screened atomic.Int32
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/favicon.ico" {
			w.WriteHeader(204)
			return
		}
		requests.Add(1)
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<title>Window</title><p>private page body</p>")
	}))
	defer site.Close()
	store, ctx := sqltest.Database(t)
	files, err := snapshots.NewFileSnapshots(store, t.TempDir())
	sqltest.Require(t, err)
	defer files.Close()
	session, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	policy, err := store.PermissionSnapshot(ctx)
	sqltest.Require(t, err)
	sqltest.Require(t, store.SetPermissionDefaults(ctx, p.DefaultsChange{Revision: policy.Revision, Level: p.LevelFull}))
	w, err := store.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "打开网页"})
	sqltest.Require(t, err)
	w = sqltest.ClaimDelegationFixture(t, store, ctx, w.ID)
	var resumed atomic.Value
	var elapsed atomic.Int64
	launcher := New(Config{Executable: executable, RequestScreen: func(ctx context.Context, address string, _ map[string]string) error {
		screened.Add(1)
		if strings.HasSuffix(address, "/next") {
			_, work := browser.WindowOwner(ctx)
			resumed.Store(work)
		}
		return nil
	}})
	launcher.testHosts = map[string]string{"window.test:80": strings.TrimPrefix(site.URL, "http://")}
	lifetime, cancel := context.WithCancel(ctx)
	manager := browser.New(lifetime, store, launcher, browser.WithSnapshots(files), browser.WithNavigationAuthorizer(approval.NewDispatcher(store)),
		browser.WithClock(func() time.Time { return time.Now().Add(time.Duration(elapsed.Load())) }))
	defer func() { cancel(); manager.Wait() }()
	reg := tools.New(store, nil, nil, nil, manager, nil)
	call := tool.Call{ToolCall: llm.ToolCall{Name: "browser.manage_windows", ID: "open", Arguments: `{"action":"open","url":"http://window.test/"}`}, Step: 1}
	action, needed, err := reg.ApprovalFor(ctx, w, 1, call)
	if err != nil || !needed || !action.Navigation {
		t.Fatal(action, needed, err)
	}
	result := sqltest.InvokeAuthorized(reg, ctx, w, call, action)
	var opened bc.Result
	if result.Outcome != toolresult.ToolCompleted || json.Unmarshal([]byte(result.Content), &opened) != nil || opened.Run.WorkID != w.ID || opened.Page != nil || screened.Load() == 0 || requests.Load() != 1 {
		run, _ := manager.Get(ctx, session.ID, action.WindowID)
		t.Fatalf("open=%s work=%q reason=%q screened=%d requests=%d", result.Content, run.WorkID, run.Reason, screened.Load(), requests.Load())
	}
	sqltest.Require(t, store.Finish(ctx, w, "打开了", ""))
	id := opened.Run.ID
	lookup := func() bc.Snapshot {
		t.Helper()
		run, err := manager.Get(ctx, session.ID, id)
		sqltest.Require(t, err)
		return run
	}
	elapsed.Store(int64(9 * time.Minute))
	time.Sleep(1100 * time.Millisecond)
	run := lookup()
	if run.Status != bc.Ready || run.WorkStatus != "completed" || !slices.Contains(run.AllowedActions, "takeover") || slices.Contains(run.AllowedActions, "stop_task") {
		t.Fatal(run)
	}
	view, err := manager.SubscribeFrames(ctx, session.ID, id, bc.StreamObserve, run.Revision)
	sqltest.Require(t, err)
	defer view.Close()
	select {
	case frame := <-view.Frames:
		if len(frame.JPEG) == 0 {
			t.Fatal("missing live frame")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("live timeout")
	}
	elapsed.Add(int64(11 * time.Minute))
	time.Sleep(1100 * time.Millisecond)
	view.Close()
	for _, kind := range []string{"takeover", "return"} {
		_, err := manager.Act(ctx, session.ID, id, bc.User, bc.Action{Kind: kind, Revision: lookup().Revision})
		sqltest.Require(t, err)
	}
	w, err = store.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "继续浏览"})
	sqltest.Require(t, err)
	w = sqltest.ClaimDelegationFixture(t, store, ctx, w.ID)
	browse := tool.Call{ToolCall: llm.ToolCall{Name: "browser.browse", ID: "reuse", Arguments: `{"task_id":"` + id + `","title":"继续","task":"继续浏览"}`}, Step: 1}
	reuse := sqltest.Invoke(reg, ctx, w, browse)
	run = lookup()
	if run.WorkID == opened.Run.WorkID || run.WorkStatus != "queued" || len(run.Tabs) != 1 || len(opened.Run.Tabs) != 1 || run.Tabs[0].ID != opened.Run.Tabs[0].ID {
		t.Fatal(reuse, run)
	}
	child := sqltest.ClaimDelegationFixture(t, store, ctx, run.WorkID)
	next, err := manager.Act(ctx, session.ID, id, bc.Assistant, bc.Action{Kind: "navigate", URL: "http://window.test/next", ApprovedOrigin: action.Origin, ExpectedRevision: run.Revision})
	if err != nil || next.Run.URL != "http://window.test/next" || resumed.Load() != child.ID || requests.Load() != 2 {
		t.Fatalf("reuse: %+v %v identity=%v requests=%d", next.Run, err, resumed.Load(), requests.Load())
	}
	sqltest.Require(t, store.Finish(ctx, w, "", ""))
	sqltest.Require(t, store.Finish(ctx, child, `{"status":"completed","summary":"已查看"}`, ""))
	elapsed.Add(int64(9 * time.Minute))
	time.Sleep(1100 * time.Millisecond)
	if got := lookup(); got.Status != bc.Ready || got.WorkStatus != "completed" {
		t.Fatal(got)
	}
	_, err = manager.Preview(ctx, session.ID, id, "")
	sqltest.Require(t, err)
	elapsed.Add(int64(1 * time.Minute))
	deadline := time.Now().Add(8 * time.Second)
	var persisted bc.Run
	for time.Now().Before(deadline) {
		persisted, err = store.BrowserRun(ctx, session.ID, id)
		sqltest.Require(t, err)
		if persisted.Status == bc.Closed {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if persisted.Status != bc.Closed || persisted.Reason != "work_completed" || !persisted.PreviewAvailable {
		t.Fatal(persisted)
	}
	preview, err := manager.Preview(ctx, session.ID, id, "")
	sqltest.Require(t, err)
	_, err = png.Decode(bytes.NewReader(preview.PNG))
	sqltest.Require(t, err)
}
