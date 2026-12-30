package feed_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestFeedPlanReaderContextOwnVisiblePrimaryEvidence(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	put := func(sessionID, role, text string, at time.Time) string {
		t.Helper()
		id := recorderr.NewID()
		sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
			return transaction.AppendEventAt(ctx, tx, sessionID, "", "message.created", text, role, nil, id, at)
		}))
		return id
	}
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
	put(primary.ID, "user", "Current private interest", at)
	assistantID := put(primary.ID, "assistant", "A concrete answer", at.Add(time.Minute))
	deleted := put(primary.ID, "user", "DELETED_PRIVATE_FACT", at)
	sqltest.Require(t, s.DeleteMessage(ctx, primary.ID, deleted))
	hidden := put(primary.ID, "assistant", "HIDDEN_PRIVATE_FACT", at)
	_, err = s.Pool.ExecContext(ctx, `UPDATE chat_events SET visibility='hidden' WHERE message_id=?1`, hidden)
	sqltest.Require(t, err)
	put(primary.ID, "tool", "TOOL_PRIVATE_FACT", at)
	put(primary.ID, "user", "OLD_PRIVATE_FACT", at.Add(-15*24*time.Hour))
	put(primary.ID, "user", "FUTURE_PRIVATE_FACT", at.Add(48*time.Hour))
	fork, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork,
		SourceSessionID: primary.ID, SourceMessageID: assistantID})
	sqltest.Require(t, err)
	put(fork.ID, "user", "SIDE_PRIVATE_FACT", at)
	goal, err := s.CreateGoal(ctx, primary.ID, goalsdata.Creation{Body: "Active goal detail"})
	sqltest.Require(t, err)
	tracking, err := s.CreateTrackingGoal(ctx, primary.ID, goalsdata.Creation{Body: "Active responsibility"}, "feed-context-test")
	sqltest.Require(t, err)
	finished, err := s.CreateGoal(ctx, primary.ID, goalsdata.Creation{Body: "COMPLETED_GOAL"})
	sqltest.Require(t, err)
	completed := goalsdata.Completed
	_, err = s.UpdateGoal(ctx, primary.ID, finished.ID, goalsdata.Change{Revision: finished.Revision, Status: &completed})
	sqltest.Require(t, err)
	_, err = s.CreateGoal(ctx, fork.ID, goalsdata.Creation{Body: "SIDE_GOAL"})
	sqltest.Require(t, err)
	newWork := func(sessionID string) workdata.Work {
		t.Helper()
		run, err := s.SubmitFeedRun(ctx, feeddata.RunRequest{SessionID: sessionID, Instruction: "Write a useful post", Model: "fixture"})
		sqltest.Require(t, err)
		return workdata.Work{Submission: workdata.Submission{ID: run.ID, SessionID: sessionID}}
	}
	work := newWork(primary.ID)
	plan, err := s.FeedEditorialPlan(ctx, work)
	sqltest.Require(t, err)
	if plan.ReaderContext == nil || plan.ReaderContext.ObservedAt.IsZero() || len(plan.ReaderContext.Items) != 2 {
		t.Fatalf("unexpected context: %+v", plan.ReaderContext)
	}
	items := map[string]feeddata.ReaderContextItem{}
	for _, item := range plan.ReaderContext.Items {
		items[item.ID] = item
		if strings.Contains(item.Text, "PRIVATE_FACT") || strings.Contains(item.Text, "SIDE_GOAL") || strings.Contains(item.Text, "COMPLETED_GOAL") {
			t.Fatalf("unavailable context escaped: %+v", item)
		}
	}
	for _, item := range items {
		if item.Kind == "message" {
			t.Fatal("conversation entered editorial context")
		}
	}
	for _, goal := range []goalsdata.Goal{goal, tracking} {
		item := items["goal:"+primary.ID+":"+goal.ID]
		if item.Status != "active" || item.Source != string(goal.Source) || item.At.IsZero() || !item.At.Equal(*goal.UpdatedAt) {
			t.Fatalf("goal provenance changed: %+v", item)
		}
	}
	forkPlan, err := s.FeedEditorialPlan(ctx, newWork(fork.ID))
	sqltest.Require(t, err)
	if forkPlan.ReaderContext != nil {
		t.Fatalf("side/fork work read private primary context: %+v", forkPlan.ReaderContext)
	}
	forged := work
	forged.SessionID = fork.ID
	if _, err := s.FeedEditorialPlan(ctx, forged); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("work ownership mismatch accepted: %v", err)
	}
	_, err = s.Pool.ExecContext(ctx, `UPDATE sessions SET archived_at=(strftime('%Y-%m-%d %H:%M:%f', 'now') || '000000+00:00') WHERE session_id=?1`, primary.ID)
	sqltest.Require(t, err)
	archived, err := s.FeedEditorialPlan(ctx, work)
	sqltest.Require(t, err)
	if archived.ReaderContext != nil {
		t.Fatal("archived primary still supplied reader context")
	}
}

func TestFeedPlanReaderContextBoundsAndUTF8(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	at := time.Now().UTC().Add(-time.Hour)
	var newest string
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		for i := 0; i < 40; i++ {
			newest = recorderr.NewID()
			if err := transaction.AppendEventAt(ctx, tx, primary.ID, "", "message.created", fmt.Sprintf("%02d-", i)+strings.Repeat("近况", 2000), "user", nil, newest, at.Add(time.Duration(i)*time.Second)); err != nil {
				return err
			}
		}
		return nil
	}))
	for i := 0; i < 20; i++ {
		_, err := s.CreateGoal(ctx, primary.ID, goalsdata.Creation{Body: strings.Repeat("目标", 2000)})
		sqltest.Require(t, err)
	}
	run, err := s.SubmitFeedRun(ctx, feeddata.RunRequest{SessionID: primary.ID, Instruction: "A useful post", Model: "fixture"})
	sqltest.Require(t, err)
	plan, err := s.FeedEditorialPlan(ctx, workdata.Work{Submission: workdata.Submission{ID: run.ID, SessionID: primary.ID}})
	sqltest.Require(t, err)
	if plan.ReaderContext == nil || len(plan.ReaderContext.Items) != transaction.FeedReaderGoalLimit {
		t.Fatalf("unbounded or missing context: %+v", plan.ReaderContext)
	}
	var messageCount, goalCount, total int
	var previous time.Time
	for _, item := range plan.ReaderContext.Items {
		if !utf8.ValidString(item.Text) || len(item.Text) > transaction.FeedReaderTextBytes {
			t.Fatalf("invalid excerpt: %d bytes", len(item.Text))
		}
		total += len(item.Text)
		switch item.Kind {
		case "message":
			messageCount++
			if item.At.Before(previous) {
				t.Fatal("message evidence not chronological")
			}
			previous = item.At
		case "goal":
			goalCount++
		default:
			t.Fatalf("unexpected evidence kind: %s", item.Kind)
		}
	}
	if messageCount != 0 || goalCount != transaction.FeedReaderGoalLimit || total > (transaction.FeedReaderGoalLimit)*transaction.FeedReaderTextBytes {
		t.Fatalf("unexpected bounds: messages=%d goals=%d bytes=%d", messageCount, goalCount, total)
	}
}
