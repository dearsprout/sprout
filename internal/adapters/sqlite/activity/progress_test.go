package activity_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	activitystore "github.com/dearsprout/sprout/internal/adapters/sqlite/activity"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	data "github.com/dearsprout/sprout/internal/features/activity/contract"
	"github.com/dearsprout/sprout/internal/features/delegation"
	coordinator "github.com/dearsprout/sprout/internal/features/delegation/coordinator"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job/progress"
	record "github.com/dearsprout/sprout/internal/shared/record"
)

func TestCurrentAndLateSummariesFollowBuilder(t *testing.T) {
	t.Run("same batch with header", func(t *testing.T) { replayBuilder(t, false) })
	t.Run("late header", func(t *testing.T) { replayBuilder(t, true) })
}

func replayBuilder(t *testing.T, lateHeader bool) {
	f := newActivityHTTP(t)
	child, err := sqltest.SubmitDelegation(f.s, f.ctx, f.w, workdata.Submission{ID: record.NewID(), SessionID: f.sid, ParentID: f.w.ID, Kind: "subagent", DelegationRole: workdata.DelegationAppBuilder, DelegationTitle: "搭建节日页面", Text: "制作页面"})
	sqltest.Require(t, err)
	query := coordinator.Coordinator{Store: f.s, Policy: delegation.Policy{}}
	detail := func() coordinator.TaskDetail {
		t.Helper()
		task, e := query.Detail(f.ctx, f.w, child.ID)
		sqltest.Require(t, e)
		if task.Current == nil || task.Kind != "app_builder" {
			t.Fatal(task)
		}
		return task
	}
	if task := detail(); task.Current.Kind != progress.Queued || task.Current.Phase != "规划" {
		t.Fatal(task)
	}
	child = sqltest.ClaimDelegationFixture(t, f.s, f.ctx, child.ID)
	sqltest.Require(t, f.s.Finish(f.ctx, f.w, "已安排。", ""))
	sqltest.Require(t, f.s.ProjectPendingActivities(f.ctx))
	tracker, release := f.s.TrackProgress(f.ctx, child)
	defer release()
	ctx := progress.With(f.ctx, tracker)
	progress.Phase(ctx, "规划")
	var tools []data.Tool
	check := func(want string) data.Record {
		t.Helper()
		view, err := f.s.Activity(f.ctx, f.w.ID)
		sqltest.Require(t, err)
		if view.StatusTitle != want || view.Details.Thread.StatusTitle != want || view.Subtitle != "搭建节日页面" || len(view.Details.Sections) != 2 {
			t.Fatalf("want %s got %+v", want, view)
		}
		return view
	}
	add := func(name, path, status, title string) {
		t.Helper()
		tools = append(tools, data.Tool{ID: record.NewID(), WorkID: child.ID, Name: name, Arguments: `{"path":"` + path + `"}`, Status: status, HasOutput: true, Created: time.Now().UTC().Format(time.RFC3339Nano)})
		sqltest.Require(t, f.s.Write(ctx, func(tx *common.Tx) error {
			snap, err := activitystore.ReadActivitySource(ctx, tx, f.w.ID)
			if err != nil {
				return err
			}
			snap.Tools = tools
			return activitystore.ProjectActivity(ctx, tx, snap)
		}))
		view := check(title)
		if a := view.Details.Actions[len(view.Details.Actions)-1]; a.Title != title || (status == "failed") != (a.Status == "failed") {
			t.Fatal(a)
		}
	}
	add("file.read", "app-icons.tsv", "completed", "读取 app-icons.tsv")
	header, err := f.s.ClaimActivityMonitor(ctx, time.Minute)
	sqltest.Require(t, err)
	if header.Kind != data.ThreadSummary {
		t.Fatal(header)
	}
	finishHeader := func() {
		t.Helper()
		sqltest.Require(t, f.s.FinishActivityMonitor(ctx, header, &data.Summary{Header: data.Header{Title: "搭建应用", StatusTitle: "读取图标配置", Subtitle: "确认应用是否已正式提交"}}))
	}
	if !lateHeader {
		finishHeader()
		check("读取 app-icons.tsv")
	}
	add("file.read", "index.html", "completed", "读取 index.html")
	add("file.read", "~", "failed", "读取 ~")
	call := progress.Begin(ctx, progress.Step{Kind: progress.InputReview, Role: "app_builder"})
	check("正在检查输入内容")
	call.Provider()
	check("等待模型响应")
	call.Data(progress.Thinking, "", 18, 0)
	initial := check("正在思考搭建方案")
	seq := initial.Details.Seq
	for range 512 {
		call.Data(progress.Thinking, "", 2, 0)
	}
	call.Tick()
	live := check("正在思考搭建方案")
	if live.Details.Seq != seq || !live.Details.Sections[1].Current.Last.After(initial.Details.Sections[1].Current.Last) {
		t.Fatal("stream data changed sequence or missing live activity")
	}
	first := detail()
	if first.Current.Thinking != 1042 || first.Current.ModelCall != 1 || first.Current.Role != "app_builder" || len(first.Timeline) < 2 || first.Recent != nil || *first.Calls != 1 || !first.Current.Last.Equal(live.Details.Sections[1].Current.Last) {
		t.Fatal(first)
	}
	if lateHeader {
		finishHeader()
	}
	check("正在思考搭建方案")
	earlier, err := f.s.ClaimActivityMonitor(ctx, time.Minute)
	sqltest.Require(t, err)
	if earlier.Kind != data.StepSummary {
		t.Fatal(earlier)
	}
	call.Data(progress.Arguments, "app_builder.finalize_plan", 0, 80)
	check("正在准备工具参数")
	call.ProviderDone(500, true)
	check("正在检查输出内容")
	call.End()
	add("app_builder.finalize_plan", "", "completed", "保存搭建计划")
	progress.Phase(ctx, "制作")
	write := progress.Begin(ctx, progress.Step{Kind: progress.Tool, Tool: "file.write"})
	check("正在写入文件")
	late := &data.Summary{}
	for _, e := range earlier.Input.Steps {
		late.Actions = append(late.Actions, data.ActionText{Index: e.Index, Title: "较早的读取", Subtitle: "已检查", Report: "已检查"})
	}
	sqltest.Require(t, f.s.FinishActivityMonitor(ctx, earlier, late))
	check("正在写入文件")
	write.End()
	add("file.write", "index.html", "completed", "写入 index.html")
	events, err := f.s.ActivityEvents(ctx, seq)
	sqltest.Require(t, err)
	if len(events) < 5 {
		t.Fatal("transitions not published", events)
	}
	for _, u := range events {
		if u.Thread.StatusTitle == "读取图标配置" || u.Thread.Subtitle == "确认应用是否已正式提交" {
			t.Fatal(u)
		}
		if v := u.Sections[1].Current; v != nil && (v.Label != u.Thread.StatusTitle || v.Started.IsZero() || v.Last.IsZero()) {
			t.Fatal(u)
		}
	}
	list, err := query.List(ctx, f.w)
	sqltest.Require(t, err)
	if len(list) != 1 || list[0].Current.Phase != "制作" || *list[0].Tokens != 500 || len(list[0].Recent) != 3 {
		t.Fatal(list)
	}
	raw, _ := json.Marshal(list)
	if strings.Contains(string(raw), "timeline") || strings.Contains(string(raw), "PRIVATE") {
		t.Fatal(string(raw))
	}
	progress.Phase(ctx, "验证")
	audit := progress.Begin(ctx, progress.Step{Kind: progress.Tool, Tool: "app_builder.audit"})
	check("正在检查应用页面")
	progress.Phase(ctx, "审查")
	check("正在审查应用")
	content := progress.Begin(ctx, progress.Step{Kind: progress.InputReview, Role: "browser"})
	content.Provider()
	security := progress.Begin(ctx, progress.Step{Kind: progress.InputReview, Role: "app_builder"})
	security.Provider()
	check("正在审查应用")
	security.End()
	check("正在审查应用")
	content.End()
	check("正在审查应用")
	progress.Phase(ctx, "提交")
	audit.End()
}

func TestProgressLeaseAndParkedWait(t *testing.T) {
	f := newActivityHTTP(t)
	child, err := sqltest.SubmitDelegation(f.s, f.ctx, f.w, workdata.Submission{ID: record.NewID(), SessionID: f.sid, ParentID: f.w.ID, Kind: "subagent", Text: "检查"})
	sqltest.Require(t, err)
	child = sqltest.ClaimDelegationFixture(t, f.s, f.ctx, child.ID)
	query := coordinator.Coordinator{Store: f.s, Policy: delegation.Policy{}}
	assert := func(kind string, calls int) {
		t.Helper()
		task, e := query.Detail(f.ctx, f.w, child.ID)
		sqltest.Require(t, e)
		if task.Current == nil || task.Current.Kind != kind || *task.Calls != calls {
			t.Fatal(task, kind)
		}
	}
	tracker, release := f.s.TrackProgress(f.ctx, child)
	old := progress.Begin(progress.With(f.ctx, tracker), progress.Step{Kind: progress.InputReview})
	old.Provider()
	old.Data(progress.Thinking, "", 100, 0)
	sqltest.Require(t, f.s.ProjectPendingActivities(f.ctx))
	release()
	assert(progress.Thinking, 1)
	sqltest.ExpireDelegationLease(t, f.s, f.ctx, child.ID)
	assert(progress.Recovering, 1)
	expired, err := f.s.Activity(f.ctx, f.w.ID)
	sqltest.Require(t, err)
	if expired.Details.Sections[1].Current.Kind != progress.Recovering || expired.StatusTitle != "等待恢复任务" {
		t.Fatal(expired)
	}
	again := sqltest.ClaimDelegationFixture(t, f.s, f.ctx, child.ID)
	next, done := f.s.TrackProgress(f.ctx, again)
	defer done()
	assert(progress.Preparing, 1)
	newCall := progress.Begin(progress.With(f.ctx, next), progress.Step{Kind: progress.InputReview})
	newCall.Provider()
	old.Data(progress.Output, "", 0, 400)
	old.End()
	assert(progress.WaitingModel, 2)
	newCall.ProviderDone(21, true)
	newCall.End()
	_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE work_items SET status='queued',phase='admission',lease_owner_id=NULL,updated_at=utc_now() WHERE work_id=?`, child.ID)
	sqltest.Require(t, err)
	_, err = f.s.Pool.ExecContext(f.ctx, `UPDATE work_executions SET lease_expires_at=NULL,approval_expires_at=? WHERE work_id=?`, common.TimeBind(time.Now().Add(time.Minute)), child.ID)
	sqltest.Require(t, err)
	assert(progress.Approval, 2)
	sqltest.Require(t, f.s.ProjectPendingActivities(f.ctx))
	view, err := f.s.Activity(f.ctx, f.w.ID)
	sqltest.Require(t, err)
	if view.Details.Sections[1].Current.Kind != progress.Approval {
		t.Fatal(view)
	}
}
