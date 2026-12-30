package activity_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
)

func TestActivityTitleIsBoundToWorkPhaseAndLease(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "activity monitor test"})
	sqltest.Require(t, err)
	submitted, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, GoalCategory: "interests", Text: "private user text"})
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, `UPDATE work_items SET priority=1000 WHERE work_id=?1`, submitted.ID)
	sqltest.Require(t, err)
	work, err := s.Claim(ctx, "activity-monitor-test", time.Minute)
	sqltest.Require(t, err)
	if work.ID != submitted.ID {
		t.Fatalf("claimed %s, want %s", work.ID, submitted.ID)
	}
	read := func() activitydata.AssistantStatus {
		t.Helper()
		status, err := s.AssistantStatus(ctx, session.ID)
		sqltest.Require(t, err)
		return status
	}
	findTarget := func() activitydata.ActivityTitleTarget {
		t.Helper()
		targets, err := s.ActivityTitleTargets(ctx)
		sqltest.Require(t, err)
		for _, target := range targets {
			if target.WorkID == work.ID {
				return target
			}
		}
		t.Fatal("no monitor target for live work")
		return activitydata.ActivityTitleTarget{}
	}
	before := read()
	if before.Status != activitydata.AssistantWorking || before.Label != "努力工作中" || before.ActivityDescription != "设置目标" {
		t.Fatalf("default work status: %+v", before)
	}
	events, err := s.Events(ctx, session.ID, 0, 100)
	sqltest.Require(t, err)
	target := findTarget()
	if target.Activity != activitydata.AssistantSettingGoal || target.Generation != work.Generation || target.Owner != work.Owner {
		t.Fatalf("wrong work phase selected: %+v", target)
	}
	sqltest.Require(t, s.SetActivityTitle(ctx, target, "梳理兴趣方向"))
	updated := read()
	if updated.ActivityDescription != "梳理兴趣方向" || updated.Status != before.Status || updated.Label != before.Label ||
		updated.MessageID != before.MessageID || updated.Revision == before.Revision || !updated.UpdatedAt.After(*before.UpdatedAt) {
		t.Fatalf("monitor did not publish a distinct activity title: %+v", updated)
	}
	sqltest.Require(t, s.SetActivityTitle(ctx, target, "梳理兴趣方向"))
	if unchanged := read(); unchanged.Revision != updated.Revision || !unchanged.UpdatedAt.Equal(*updated.UpdatedAt) {
		t.Fatalf("same title changed status revision: %+v", unchanged)
	}
	currentEvents, err := s.Events(ctx, session.ID, 0, 100)
	sqltest.Require(t, err)
	messages, err := s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	if len(currentEvents) != len(events) || len(messages) != 1 || messages[0].Text != "private user text" {
		t.Fatalf("monitor appended chat history: events=%d before=%d messages=%+v", len(currentEvents), len(events), messages)
	}

	sqltest.Require(t, sqltest.CommitFixture(s, ctx, work, json.RawMessage(`{"activity":"creating_file"}`)))
	if current := read(); current.ActivityDescription != "创建文件" || current.Revision == updated.Revision {
		t.Fatalf("new work phase kept previous title: %+v", current)
	}
	if err := s.SetActivityTitle(ctx, target, "陈旧活动"); !errors.Is(err, job.ErrLease) {
		t.Fatalf("old phase write: %v", err)
	}
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, work, json.RawMessage(`{"activity":"browsing_web"}`)))
	newPhase := findTarget()
	if newPhase.Activity != activitydata.ActivityBrowsingWeb || read().ActivityDescription != "" {
		t.Fatalf("monitor-only stage altered its default status: %+v", newPhase)
	}
	sqltest.Require(t, s.SetActivityTitle(ctx, newPhase, "查看网页内容"))
	_, err = s.Pool.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now') || '000000+00:00') WHERE work_id=?1`, work.ID)
	sqltest.Require(t, err)
	if expired := read(); expired.Status != activitydata.AssistantOnline || expired.ActivityDescription != "" || expired.RecoveringCount != 1 {
		t.Fatalf("expired work kept title: %+v", expired)
	}
	if err := s.SetActivityTitle(ctx, newPhase, "过期活动"); !errors.Is(err, job.ErrLease) {
		t.Fatalf("expired lease write: %v", err)
	}
	work, err = s.Claim(ctx, "activity-monitor-recovery", time.Minute)
	sqltest.Require(t, err)
	newLease := findTarget()
	if newLease.Generation != newPhase.Generation+1 || newLease.PreviousTitle != "" {
		t.Fatalf("reclaimed work inherited old title: %+v", newLease)
	}
	if err := s.SetActivityTitle(ctx, newPhase, "陈旧代次"); !errors.Is(err, job.ErrLease) {
		t.Fatalf("previous generation write: %v", err)
	}
	sqltest.Require(t, s.SetActivityTitle(ctx, newLease, "检查网页内容"))
	_, err = s.Pool.ExecContext(ctx, `UPDATE work_items SET status='queued', phase='admission', lease_owner_id=NULL WHERE work_id=?1`, work.ID)
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=NULL, approval_expires_at=(strftime('%Y-%m-%d %H:%M:%f', 'now', '+1 minute') || '000000+00:00') WHERE work_id=?1`, work.ID)
	sqltest.Require(t, err)
	if waiting := read(); waiting.Status != activitydata.AssistantAwaitingApproval || waiting.Label != "等待审批" || waiting.ActivityDescription != "" {
		t.Fatalf("monitor title replaced approval status: %+v", waiting)
	}
	sqltest.Require(t, s.CancelWork(ctx, work.ID))
	if idle := read(); idle.Status != activitydata.AssistantOnline || idle.ActivityDescription != "" {
		t.Fatalf("terminal work kept title: %+v", idle)
	}
	if err := s.SetActivityTitle(ctx, newLease, "终态写入"); !errors.Is(err, job.ErrLease) {
		t.Fatalf("terminal work accepted an old title: %v", err)
	}
}
