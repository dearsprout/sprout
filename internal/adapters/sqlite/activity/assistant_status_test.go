package activity_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	chatstore "github.com/dearsprout/sprout/internal/adapters/sqlite/chat"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestAssistantStatusProjectsSessionWorkAndLease(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "status session"})
	sqltest.Require(t, err)
	other, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "separate session"})
	sqltest.Require(t, err)
	assertStatus := func(sessionID string, code activitydata.AssistantStatusCode, workID, kind string, running, queued, recovering int) activitydata.AssistantStatus {
		t.Helper()
		status, err := s.AssistantStatus(ctx, sessionID)
		sqltest.Require(t, err)
		if status.SessionID != sessionID || status.Status != code || status.WorkID != workID || status.WorkKind != kind ||
			status.RunningCount != running || status.QueuedCount != queued || status.RecoveringCount != recovering || status.Revision == "" {
			t.Fatalf("assistant status = %+v, want %s %s %s and counts %d %d %d", status, code, workID, kind, running, queued, recovering)
		}
		if status.ObservedAt.Location() != time.UTC || status.ValidUntil.Location() != time.UTC || !status.ValidUntil.After(status.ObservedAt) ||
			status.UpdatedAt != nil && (status.UpdatedAt.Location() != time.UTC || status.UpdatedAt.After(status.ObservedAt)) {
			t.Fatalf("unexpected observation timestamps: %+v", status)
		}
		return status
	}
	submit := func(sessionID, kind string, priority int) workdata.Work {
		t.Helper()
		work, err := s.Submit(ctx, workdata.Submission{SessionID: sessionID, Kind: kind, Text: "test status"})
		sqltest.Require(t, err)
		_, err = s.Pool.ExecContext(ctx, "UPDATE work_items SET priority=?2 WHERE work_id=?1", work.ID, priority)
		sqltest.Require(t, err)
		return work
	}
	claim := func(id string) workdata.Work {
		t.Helper()
		work, err := s.Claim(ctx, "status-worker", 20*time.Second)
		sqltest.Require(t, err)
		if work.ID != id {
			t.Fatalf("claimed %s, want %s", work.ID, id)
		}
		return work
	}

	initial := assertStatus(session.ID, activitydata.AssistantOnline, "", "", 0, 0, 0)
	if initial.UpdatedAt != nil || initial.Label != "空闲" || initial.ValidUntil.Sub(initial.ObservedAt) != chatstore.AssistantStatusTTL {
		t.Fatalf("initial status = %+v", initial)
	}
	chat := submit(session.ID, "chat", 1000)
	pending := assertStatus(session.ID, activitydata.AssistantOnline, "", "", 0, 1, 0)
	if pending.Revision == initial.Revision || pending.UpdatedAt == nil {
		t.Fatalf("queued work not reflected: %+v", pending)
	}
	chat = claim(chat.ID)
	prep := assertStatus(session.ID, activitydata.AssistantWorking, chat.ID, "chat", 1, 0, 0)
	model := json.RawMessage(`{"modelInFlight":true}`)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, chat, model))
	assertStatus(session.ID, activitydata.AssistantWorking, chat.ID, "chat", 1, 0, 0)
	sqltest.Require(t, s.ModelStreamEvent(ctx, chat, runagent.Event{Kind: runagent.InferenceStarted, AttemptID: "attempt"}))
	sqltest.Require(t, s.ModelStreamEvent(ctx, chat, runagent.Event{Kind: runagent.TextDelta, AttemptID: "attempt", ItemID: "item", Text: "答复正文"}))
	responding := assertStatus(session.ID, activitydata.AssistantResponding, chat.ID, "chat", 1, 0, 0)
	if responding.Label != "正在回复" || responding.ValidUntil.Sub(responding.ObservedAt) > 20*time.Second ||
		responding.Revision == prep.Revision || prep.UpdatedAt == nil || responding.UpdatedAt == nil ||
		!responding.UpdatedAt.After(*prep.UpdatedAt) {
		t.Fatalf("responding status = %+v", responding)
	}
	sqltest.Require(t, s.Renew(ctx, chat, time.Minute))
	renewed := assertStatus(session.ID, activitydata.AssistantResponding, chat.ID, "chat", 1, 0, 0)
	if renewed.Revision != responding.Revision || !renewed.ValidUntil.After(responding.ValidUntil) {
		t.Fatalf("heartbeat changed revision or did not extend validity: before=%+v after=%+v", responding, renewed)
	}

	sqltest.Require(t, s.ResetModelOutput(ctx, chat))
	assertStatus(session.ID, activitydata.AssistantWorking, chat.ID, "chat", 1, 0, 0)
	sqltest.Require(t, s.ModelStreamEvent(ctx, chat, runagent.Event{Kind: runagent.InferenceStarted, AttemptID: "attempt"}))
	sqltest.Require(t, s.ModelStreamEvent(ctx, chat, runagent.Event{Kind: runagent.TextDelta, AttemptID: "attempt", ItemID: "item", Text: "恢复后的答复"}))
	assertStatus(session.ID, activitydata.AssistantResponding, chat.ID, "chat", 1, 0, 0)

	research := claim(submit(session.ID, "research", 1000).ID)
	child := claim(submit(session.ID, "subagent", 1001).ID)
	otherChat := claim(submit(other.ID, "chat", 1000).ID)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, otherChat, model))
	sqltest.Require(t, s.ModelStreamEvent(ctx, otherChat, runagent.Event{Kind: runagent.InferenceStarted, AttemptID: "attempt"}))
	sqltest.Require(t, s.ModelStreamEvent(ctx, otherChat, runagent.Event{Kind: runagent.TextDelta, AttemptID: "attempt", ItemID: "item", Text: "另一个会话的正文"}))
	later := submit(session.ID, "chat", 1000)
	assertStatus(session.ID, activitydata.AssistantResponding, chat.ID, "chat", 3, 1, 0)
	assertStatus(other.ID, activitydata.AssistantResponding, otherChat.ID, "chat", 1, 0, 0)

	sqltest.Require(t, sqltest.CommitFixture(s, ctx, chat, json.RawMessage(`{"pending":[{"id":"call","name":"lookup"}],"toolInFlight":"call"}`)))
	assertStatus(session.ID, activitydata.AssistantWorking, child.ID, "subagent", 3, 1, 0)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, child, model))
	assertStatus(session.ID, activitydata.AssistantWorking, child.ID, "subagent", 3, 1, 0)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, chat, model))
	assertStatus(session.ID, activitydata.AssistantWorking, child.ID, "subagent", 3, 1, 0)
	sqltest.Require(t, s.ModelStreamEvent(ctx, chat, runagent.Event{Kind: runagent.InferenceStarted, AttemptID: "attempt"}))
	sqltest.Require(t, s.ModelStreamEvent(ctx, chat, runagent.Event{Kind: runagent.TextDelta, AttemptID: "attempt", ItemID: "item", Text: "最终正文"}))
	assertStatus(session.ID, activitydata.AssistantResponding, chat.ID, "chat", 3, 1, 0)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, chat, json.RawMessage(`{"final":"done"}`)))
	assertStatus(session.ID, activitydata.AssistantWorking, child.ID, "subagent", 3, 1, 0)
	sqltest.Require(t, s.Finish(ctx, chat, "", "model failed"))
	working := assertStatus(session.ID, activitydata.AssistantWorking, child.ID, "subagent", 2, 1, 0)
	if working.Label != "努力工作中" {
		t.Fatalf("working status = %+v", working)
	}
	sqltest.Require(t, s.CancelWork(ctx, later.ID))
	sqltest.Require(t, s.CancelWork(ctx, child.ID))
	beforeExpiry := assertStatus(session.ID, activitydata.AssistantWorking, research.ID, "research", 1, 0, 0)
	var expiredAt time.Time
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `UPDATE work_executions SET lease_expires_at=utc_now() WHERE work_id=?1 RETURNING lease_expires_at`, research.ID).Scan(common.TimeInto(&expiredAt)))
	recovering := assertStatus(session.ID, activitydata.AssistantOnline, "", "", 0, 0, 1)
	if recovering.UpdatedAt == nil || !recovering.UpdatedAt.Equal(expiredAt) || recovering.Revision == beforeExpiry.Revision {
		t.Fatalf("expiry not reflected: %+v", recovering)
	}
	resumed := claim(research.ID)
	assertStatus(session.ID, activitydata.AssistantWorking, resumed.ID, "research", 1, 0, 0)
	sqltest.Require(t, s.Finish(ctx, resumed, "", ""))
	assertStatus(session.ID, activitydata.AssistantOnline, "", "", 0, 0, 0)
	assertStatus(other.ID, activitydata.AssistantResponding, otherChat.ID, "chat", 1, 0, 0)
	sqltest.Require(t, s.CancelWork(ctx, otherChat.ID))

	_, err = s.AssistantStatus(ctx, "missing-"+session.ID)
	if !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("missing session returned %v", err)
	}
	_, err = s.Pool.ExecContext(ctx, "UPDATE sessions SET archived_at=(strftime('%Y-%m-%d %H:%M:%f', 'now') || '000000+00:00') WHERE session_id=?1", session.ID)
	sqltest.Require(t, err)
	_, err = s.AssistantStatus(ctx, session.ID)
	if !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("archived session returned %v", err)
	}
}

func TestAssistantActivityFollowsTheSelectedLiveChat(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "goal intake"})
	sqltest.Require(t, err)
	other, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "another conversation"})
	sqltest.Require(t, err)
	goal, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "I want to set an interest goal.", GoalCategory: "interests"})
	sqltest.Require(t, err)
	owned, err := s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	if len(owned) != 1 {
		t.Fatalf("messages = %+v", owned)
	}
	read := func(id string) activitydata.AssistantStatus {
		t.Helper()
		status, err := s.AssistantStatus(ctx, id)
		sqltest.Require(t, err)
		return status
	}
	if status := read(session.ID); status.ActivityDescription != "" || status.MessageID != "" {
		t.Fatalf("queued activity is visible: %+v", status)
	}
	goal, err = s.Claim(ctx, "goal-worker", time.Minute)
	sqltest.Require(t, err)
	status := read(session.ID)
	if status.WorkID != goal.ID || status.ActivityDescription != "设置目标" || status.MessageID != owned[0].ID {
		t.Fatalf("activity = %+v, message = %+v", status, owned[0])
	}

	_, err = s.Submit(ctx, workdata.Submission{SessionID: other.ID, Text: "Another topic"})
	sqltest.Require(t, err)
	parallel, err := s.Claim(ctx, "other-worker", time.Minute)
	sqltest.Require(t, err)
	focus := read(other.ID)
	if focus.WorkID != parallel.ID || focus.ActivityDescription != "" || focus.MessageID == "" || focus.MessageID == status.MessageID {
		t.Fatalf("another session's focus = %+v", focus)
	}
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, parallel, json.RawMessage(`{"activity":"<b>arbitrary activity</b>"}`)))
	if status := read(other.ID); status.ActivityDescription != "" || status.Revision != focus.Revision {
		t.Fatalf("unrecognized activity changed projection: %+v", status)
	}
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, parallel, json.RawMessage(`{"activity":"setting_goal"}`)))
	if status := read(other.ID); status.ActivityDescription != "设置目标" || status.Revision == focus.Revision ||
		status.UpdatedAt == nil || !status.UpdatedAt.After(*focus.UpdatedAt) {
		t.Fatalf("runtime goal activity did not update revision/time: %+v", status)
	}
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, parallel, json.RawMessage(`{"activity":"creating_file"}`)))
	creating := read(other.ID)
	if creating.ActivityDescription != "创建文件" || creating.MessageID != focus.MessageID {
		t.Fatalf("file activity lost its own message reference: %+v", creating)
	}
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, parallel, json.RawMessage(`{"activity":"","modelInFlight":true}`)))
	resuming := read(other.ID)
	if resuming.ActivityDescription != "" || resuming.Status != activitydata.AssistantWorking ||
		resuming.Revision == creating.Revision || resuming.MessageID != focus.MessageID {
		t.Fatalf("completed tool activity stuck during reply: %+v", resuming)
	}
	sqltest.Require(t, s.CancelWork(ctx, parallel.ID))
	if status := read(other.ID); status.ActivityDescription != "" || status.MessageID != "" {
		t.Fatalf("cancel left activity visible: %+v", status)
	}
	sqltest.Require(t, s.Finish(ctx, goal, "Goal created", ""))
	if status := read(session.ID); status.ActivityDescription != "" || status.MessageID != "" || status.Status != activitydata.AssistantOnline {
		t.Fatalf("completion left activity visible: %+v", status)
	}
}
