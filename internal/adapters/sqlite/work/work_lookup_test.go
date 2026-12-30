package work_test

import (
	"errors"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	delegationdata "github.com/dearsprout/sprout/internal/features/delegation/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestWorkLookupBeyondListLimit(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "background timeline"})
	sqltest.Require(t, err)
	parent, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Kind: "subagent", Text: "original objective"})
	sqltest.Require(t, err)
	claimed, err := s.Claim(ctx, "background worker", time.Minute)
	sqltest.Require(t, err)
	if claimed.ID != parent.ID {
		t.Fatalf("claimed = %s, expected %s", claimed.ID, parent.ID)
	}
	sqltest.Require(t, s.Finish(ctx, claimed, "previous result", ""))
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		for range 201 {
			var row workdata.Work
			if err := transaction.Submit(ctx, tx, workdata.Submission{ID: recorderr.NewID(), SessionID: session.ID, Kind: "chat", Text: "newer work"}, &row); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, "UPDATE work_items SET status='cancelled' WHERE session_id=?1 AND kind='chat'", session.ID)
		return err
	}))
	recent, err := s.Work(ctx, session.ID)
	sqltest.Require(t, err)
	if len(recent) != 200 {
		t.Fatalf("recent work count = %d", len(recent))
	}
	for _, work := range recent {
		if work.ID == parent.ID {
			t.Fatal("old parent still in recent list")
		}
	}
	background, err := s.DelegationTasks(ctx, delegationdata.TaskQuery{SessionID: session.ID, ID: parent.ID})
	sqltest.Require(t, err)
	if len(background) != 0 {
		t.Fatalf("background = %+v", background)
	}
	found, err := s.WorkByID(ctx, session.ID, parent.ID)
	sqltest.Require(t, err)
	if found.Result != "previous result" {
		t.Fatalf("old content = %+v", found)
	}
	if _, err := s.WorkByID(ctx, "another session", parent.ID); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("cross-session work lookup = %v", err)
	}
}
