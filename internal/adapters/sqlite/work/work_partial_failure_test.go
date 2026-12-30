package work_test

import (
	"errors"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
)

func TestWorkPartialResultRetainsFailureAndPublishesOnce(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "partial failure"})
	sqltest.Require(t, err)
	submitted, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Kind: "chat", Text: "compare sources"})
	sqltest.Require(t, err)
	work, err := s.Claim(ctx, "partial-test", time.Minute)
	sqltest.Require(t, err)
	if work.ID != submitted.ID {
		t.Fatal(work.ID)
	}
	const partial = "已核实第一个来源；第二个来源未能完成。"
	const reason = "model recovery exhausted (provider, 2/2)"
	sqltest.Require(t, s.Finish(ctx, work, partial, reason))
	saved, err := s.WorkByID(ctx, session.ID, work.ID)
	sqltest.Require(t, err)
	if saved.State != "failed" || saved.Result != partial || saved.Error != reason {
		t.Fatalf("work=%+v", saved)
	}
	if err := s.Finish(ctx, work, partial, reason); !errors.Is(err, job.ErrLease) {
		t.Fatalf("terminal replay: %v", err)
	}
	messages, err := s.Messages(ctx, session.ID, 100)
	sqltest.Require(t, err)
	count := 0
	for _, message := range messages {
		if message.Role == "assistant" && message.Text == partial {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("partial result copies=%d", count)
	}
	events, err := s.Events(ctx, session.ID, 0, 100)
	sqltest.Require(t, err)
	if len(events) == 0 || events[len(events)-1].Type != "work.failed" {
		t.Fatalf("events=%+v", events)
	}
}
