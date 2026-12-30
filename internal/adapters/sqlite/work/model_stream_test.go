package work_test

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
)

func TestModelOutputItemsLifecycleAndLeaseIsolation(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "output lifetime"})
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "hello"})
	sqltest.Require(t, err)
	work, err := s.Claim(ctx, "first", time.Minute)
	sqltest.Require(t, err)
	checkpoint := json.RawMessage(`{"modelInFlight":true,"activity":""}`)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, work, checkpoint))
	send := func(kind runagent.EventKind, attempt, item string) {
		t.Helper()
		sqltest.Require(t, s.ModelStreamEvent(ctx, work, runagent.Event{Kind: kind, AttemptID: attempt, ItemID: item, Text: "text"}))
	}
	check := func(want activitydata.AssistantStatusCode) activitydata.AssistantStatus {
		t.Helper()
		v, e := s.AssistantStatus(ctx, session.ID)
		sqltest.Require(t, e)
		if v.Status != want {
			t.Fatalf("status=%+v want %s", v, want)
		}
		return v
	}
	send(runagent.InferenceStarted, "one", "")
	check(activitydata.AssistantWorking)
	send(runagent.TextDelta, "one", "a")
	first := check(activitydata.AssistantResponding)
	send(runagent.TextDelta, "one", "a")
	if v := check(activitydata.AssistantResponding); v.Revision != first.Revision {
		t.Fatal("duplicate item changed status revision")
	}
	send(runagent.TextDelta, "one", "b")
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, work, checkpoint)) // saving an in-flight checkpoint preserves item lifetime
	send(runagent.ItemCompleted, "one", "a")
	check(activitydata.AssistantResponding)
	send(runagent.ItemCompleted, "one", "a")
	check(activitydata.AssistantResponding)
	send(runagent.ItemCompleted, "one", "b")
	check(activitydata.AssistantWorking)
	send(runagent.TextDelta, "one", "c")
	send(runagent.InferenceComplete, "one", "")
	check(activitydata.AssistantWorking)
	send(runagent.TextDelta, "one", "late")
	check(activitydata.AssistantWorking)
	send(runagent.InferenceStarted, "two", "")
	send(runagent.TextDelta, "two", "a")
	send(runagent.InferenceComplete, "one", "")
	check(activitydata.AssistantResponding)
	// Specific tool work has precedence even if an output item is still tracked.
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, work, json.RawMessage(`{"modelInFlight":true,"activity":"creating_file"}`)))
	if v := check(activitydata.AssistantWorking); v.ActivityDescription != "创建文件" {
		t.Fatalf("lost tool activity: %+v", v)
	}
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, work, checkpoint))
	check(activitydata.AssistantResponding)
	// An expired owner cannot remove or add items after the next owner claims.
	_, err = s.Pool.ExecContext(ctx, `UPDATE work_executions SET lease_expires_at=utc_now() WHERE work_id=?1`, work.ID)
	sqltest.Require(t, err)
	check(activitydata.AssistantOnline)
	old := work
	work, err = s.Claim(ctx, "second", time.Minute)
	sqltest.Require(t, err)
	check(activitydata.AssistantWorking)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, work, checkpoint))
	send(runagent.InferenceStarted, "three", "")
	send(runagent.TextDelta, "three", "a")
	err = s.ModelStreamEvent(ctx, old, runagent.Event{Kind: runagent.InferenceComplete, AttemptID: "two"})
	if !errors.Is(err, job.ErrLease) {
		t.Fatalf("old lease accepted: %v", err)
	}
	check(activitydata.AssistantResponding)
	sqltest.Require(t, s.CancelWork(ctx, work.ID))
	check(activitydata.AssistantOnline)
	err = s.ModelStreamEvent(ctx, work, runagent.Event{Kind: runagent.TextDelta, AttemptID: "three", ItemID: "late"})
	if !errors.Is(err, job.ErrLease) {
		t.Fatalf("cancelled work accepted delta: %v", err)
	}
	var count int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT COALESCE(json_array_length(metadata_json,'$.modelOutput.items'),0) FROM work_items WHERE work_id=?1`, work.ID).Scan(&count))
	if count != 0 {
		t.Fatalf("cancel retained output items: %d", count)
	}
}

func TestModelOutputPrivateWorkNeverPublishes(t *testing.T) {
	for _, flags := range []string{`{"delegationRecipientId":"private-recipient"}`, `{"delegationContinuation":true}`, `{"onboardingPhase":"welcome"}`} {
		t.Run(flags, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "private"})
			sqltest.Require(t, err)
			_, err = s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "hello"})
			sqltest.Require(t, err)
			work, err := s.Claim(ctx, "worker", time.Minute)
			sqltest.Require(t, err)
			sqltest.Require(t, sqltest.CommitFixture(s, ctx, work, json.RawMessage(`{"modelInFlight":true}`)))
			_, err = s.Pool.ExecContext(ctx, `UPDATE work_items SET metadata_json=json_patch(metadata_json,?2) WHERE work_id=?1`, work.ID, flags)
			sqltest.Require(t, err)
			// Deliberately pass the old public Work value: persisted visibility wins.
			sqltest.Require(t, s.ModelStreamEvent(ctx, work, runagent.Event{Kind: runagent.InferenceStarted, AttemptID: "private"}))
			sqltest.Require(t, s.ModelStreamEvent(ctx, work, runagent.Event{Kind: runagent.TextDelta, AttemptID: "private", ItemID: "item", Text: "secret"}))
			v, err := s.AssistantStatus(ctx, session.ID)
			sqltest.Require(t, err)
			if v.Status == activitydata.AssistantResponding {
				t.Fatalf("private status=%+v", v)
			}
			events, err := s.Events(ctx, session.ID, 0, 100)
			sqltest.Require(t, err)
			for _, event := range events {
				if sqltest.EventMessage(t, event).Text == "secret" {
					t.Fatal("private delta escaped")
				}
			}
		})
	}
}

func TestPublishIntermediateMessageSplitsBubbles(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "multi-bubble"})
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "帮我建个目标"})
	sqltest.Require(t, err)
	work, err := s.Claim(ctx, "worker", time.Minute)
	sqltest.Require(t, err)
	const body = "  先查一下。\n\n"
	sqltest.Require(t, s.PublishIntermediateMessage(ctx, work, 1, body))
	// Retries must not duplicate a message, and whitespace alone is not a message.
	sqltest.Require(t, s.PublishIntermediateMessage(ctx, work, 1, body))
	sqltest.Require(t, s.PublishIntermediateMessage(ctx, work, 2, " \n"))
	sqltest.Require(t, s.Finish(ctx, work, "完成。", ""))

	messages, err := s.Messages(ctx, session.ID, 20)
	sqltest.Require(t, err)
	if len(messages) != 3 || messages[1].Text != body || messages[2].Text != "完成。" {
		t.Fatalf("unexpected messages: %+v", messages)
	}
	events, err := s.Events(ctx, session.ID, 0, 100)
	sqltest.Require(t, err)
	var replies []string
	for _, ev := range events {
		if !slices.Contains([]string{"message.created", "work.queued", "work.running", "work.completed"}, ev.Type) {
			t.Fatalf("unexpected event %s", ev.Type)
		}
		if ev.Type == "message.created" && sqltest.EventMessage(t, ev).Role == "assistant" {
			replies = append(replies, sqltest.EventMessage(t, ev).Text)
		}
	}
	if !slices.Equal(replies, []string{body, "完成。"}) {
		t.Fatalf("unexpected assistant events: %q", replies)
	}
}

func TestMultiPartModelReplyPublishesOnlyCompleteMessage(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "stream"})
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "hello"})
	sqltest.Require(t, err)
	w, err := s.Claim(ctx, "worker", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.CommitFixture(s, ctx, w, json.RawMessage(`{"modelInFlight":true}`)))
	send := func(kind runagent.EventKind, text string) {
		t.Helper()
		sqltest.Require(t, s.ModelStreamEvent(ctx, w, runagent.Event{Kind: kind, AttemptID: "once", ItemID: "bubble", Text: text}))
	}
	send(runagent.InferenceStarted, "")
	send(runagent.TextDelta, "第一段")
	send(runagent.TextDelta, "\n\n")
	send(runagent.TextDelta, "第二段")
	send(runagent.ItemCompleted, "")
	send(runagent.InferenceComplete, "")
	const body = "第一段\n\n第二段"
	sqltest.Require(t, s.Finish(ctx, w, body, ""))

	// Check persistence separately from the public projection.
	var fragments int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM chat_events WHERE event_name NOT IN ('message.created','work.queued','work.running','work.completed')`).Scan(&fragments))
	if fragments != 0 {
		t.Fatalf("persisted %d reply fragments", fragments)
	}
	events, err := s.Events(ctx, session.ID, 0, 100)
	sqltest.Require(t, err)
	var replies []string
	for _, ev := range events {
		if !slices.Contains([]string{"message.created", "work.queued", "work.running", "work.completed"}, ev.Type) {
			t.Fatal("text fragment in conversation stream")
		}
		if ev.Type == "message.created" && sqltest.EventMessage(t, ev).Role == "assistant" {
			replies = append(replies, sqltest.EventMessage(t, ev).Text)
		}
	}
	if !slices.Equal(replies, []string{body}) {
		t.Fatalf("unexpected assistant events: %q", replies)
	}
}

func TestReplaySkipsInternalEventsBeforePagination(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "replay"})
	sqltest.Require(t, err)
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		if err := transaction.AppendEvent(ctx, tx, session.ID, "", "internal.output", "", "", nil); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE chat_events SET visibility='internal' WHERE event_name='internal.output'`); err != nil {
			return err
		}
		return transaction.AppendEvent(ctx, tx, session.ID, "", "message.created", "complete", "assistant", nil)
	}))
	events, err := s.Events(ctx, session.ID, 0, 1)
	sqltest.Require(t, err)
	if len(events) != 1 || events[0].Type != "message.created" || sqltest.EventMessage(t, events[0]).Text != "complete" {
		t.Fatalf("unexpected replay page: %+v", events)
	}
}
