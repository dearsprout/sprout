package activity_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	data "github.com/dearsprout/sprout/internal/features/activity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func TestActivityIncrementalQueue(t *testing.T) {
	f := newActivityHTTP(t)
	add := func(i int) {
		output := fmt.Sprintf("写入第 %d 项", i) + strings.Repeat("甲", 3000)
		f.tool(t, f.w, fmt.Sprintf("step-%d", i), &output, toolresult.ToolCompleted)
	}
	for i := 1; i <= 18; i++ {
		add(i)
	}
	take := func(kind string) data.Observation {
		t.Helper()
		task, err := f.s.ClaimActivityMonitor(f.ctx, time.Minute)
		sqltest.Require(t, err)
		if task.Kind != kind {
			t.Fatalf("want %s, got %+v", kind, task)
		}
		raw, _ := json.Marshal(task.Input)
		if len(raw) > 10000 || strings.Contains(string(raw), "private-secret-test") || strings.Contains(string(raw), f.w.ID) {
			t.Fatalf("unbounded input: %d", len(raw))
		}
		return task
	}
	done := func(task data.Observation, result *data.Summary) {
		t.Helper()
		sqltest.Require(t, f.s.FinishActivityMonitor(f.ctx, task, result))
	}
	noWork := func() {
		t.Helper()
		if _, err := f.s.ClaimActivityMonitor(f.ctx, time.Minute); !errors.Is(err, job.ErrNoWork) {
			t.Fatalf("expected no work, got %v", err)
		}
	}
	header := take(data.ThreadSummary)
	done(header, &data.Summary{Header: data.Header{Title: "保存资料", Subtitle: "写入文件", StatusTitle: "保存中"}})
	for batch := 0; batch < 4; batch++ {
		task := take(data.StepSummary)
		if len(task.Input.Steps) != []int{6, 6, 6, 1}[batch] || len(task.Input.RecentTitles) != []int{0, 6, 6, 10}[batch] {
			t.Fatalf("batch %d: %+v", batch, task)
		}
		if batch == 0 {
			add(19) // a newer source version must not invalidate the first batch
			sqltest.Require(t, f.s.ProjectPendingActivities(f.ctx))
			noWork()
		}
		if batch == 3 && (task.Input.RecentTitles[0] != "整理第3项" || task.Input.RecentTitles[9] != "整理第18项") {
			t.Fatal(task.Input.RecentTitles)
		}
		result := &data.Summary{}
		for j, e := range task.Input.Steps {
			if e.Index != int64(batch*6+j+1) {
				t.Fatal(e)
			}
			result.Actions = append(result.Actions, data.ActionText{Index: e.Index, Title: fmt.Sprintf("整理第%d项", e.Index), Subtitle: "已保存", Report: "保留摘要"})
		}
		if batch == 1 {
			result = nil
		}
		done(task, result)
	}
	noWork()
	sqltest.Require(t, f.s.Finish(f.ctx, f.w, "最终完成。[[widget:private-card]]\n\n其他段落", ""))
	done(take(data.ThreadSummary), nil)
	finish := take(data.FinishSummary)
	if strings.Contains(finish.Input.Result, "widget") || finish.Input.FinishStatus != "success" {
		t.Fatal(finish)
	}
	done(finish, &data.Summary{Finish: data.Finish{Status: "success", Message: "共保存 19 项。"}})
	sqltest.Require(t, f.s.Write(f.ctx, func(tx *common.Tx) error { return transaction.QueueActivity(f.ctx, tx, f.w.ID) }))
	noWork()
	page, err := f.s.ActivityActions(f.ctx, f.w.ID, data.Query{})
	sqltest.Require(t, err)
	if page.Count != 19 || len(page.Actions) != 19 {
		t.Fatal(page.Count)
	}
	for i, a := range page.Actions {
		want := fmt.Sprintf("整理第%d项", i+1)
		if i >= 6 && i < 12 {
			want = "写入 report.md"
		}
		if a.Title != want || a.Index != int64(i+1) {
			t.Fatalf("step %d: %+v", i, a)
		}
	}
	record, err := f.s.Activity(f.ctx, f.w.ID)
	sqltest.Require(t, err)
	if record.Details.Thread.FinishMessage != "共保存 19 项。" || record.Title != "保存资料" {
		t.Fatal(record)
	}
}

func TestActivityConnectorResumeStaysInMainSection(t *testing.T) {
	f := newActivityHTTP(t)
	out := "已连接"
	f.tool(t, f.w, "connect", &out, toolresult.ToolCompleted)
	sqltest.Require(t, f.s.Finish(f.ctx, f.w, "请先连接日历。", ""))
	f.monitor(t)
	next, err := f.s.Submit(f.ctx, workdata.Submission{SessionID: f.sid, ParentID: f.w.ID, Kind: "chat", ConnectorContinuation: "日历", Text: f.w.Text})
	sqltest.Require(t, err)
	next = sqltest.ClaimDelegationFixture(t, f.s, f.ctx, next.ID)
	f.tool(t, next, "list", &out, toolresult.ToolCompleted)
	sqltest.Require(t, f.s.Finish(f.ctx, next, "今天没有日程。", ""))
	sqltest.Require(t, f.s.ProjectPendingActivities(f.ctx))
	r, err := f.s.Activity(f.ctx, f.w.ID)
	sqltest.Require(t, err)
	if len(r.Details.Sections) != 1 || r.Details.Count != 2 || r.Details.Thread.FinishMessage != "今天没有日程。" {
		t.Fatal(r)
	}
}

func TestActivityFailedBatchDoesNotBlockFinish(t *testing.T) {
	f := newActivityHTTP(t)
	output := "ok"
	f.tool(t, f.w, "file.write", &output, toolresult.ToolCompleted)
	sqltest.Require(t, f.s.Finish(f.ctx, f.w, "已完成。", ""))
	f.monitor(t)
	offline := errors.New("provider unavailable")
	err := f.rt.MonitorActivityOnce(f.ctx, func(context.Context, string) (string, error) { return "", offline })
	if !errors.Is(err, offline) {
		t.Fatal(err)
	}
	task, err := f.s.ClaimActivityMonitor(f.ctx, time.Minute)
	sqltest.Require(t, err)
	if task.Kind != data.FinishSummary {
		t.Fatal(task)
	}
}
