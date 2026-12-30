package work_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestReopenPreservesConversationAndRejectsStaleCommit(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "kept"})
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "retain me"})
	sqltest.Require(t, err)
	w, err := s.Claim(ctx, "test", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, s.Migrate(ctx))
	read, err := s.WorkByID(ctx, session.ID, w.ID)
	sqltest.Require(t, err)
	if read.Text != "retain me" {
		t.Fatal("missing input")
	}
	lease := job.Lease{JobID: w.ID, Owner: w.Owner, Generation: w.Generation}
	err = s.Commit(ctx, lease, w.ID, []agent.Item{{Seq: 1}, {Seq: 3}}, agent.Checkpoint{ItemSeq: 2})
	if !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, found, err := s.Load(ctx, w.ID); err != nil || found {
		t.Fatal("partial commit", err)
	}
	lease.Generation++
	if err = s.Commit(ctx, lease, w.ID, nil, agent.Checkpoint{}); !errors.Is(err, job.ErrLease) {
		t.Fatal(err)
	}
}

func TestNativeReplacementAfterPrefixRemoval(t *testing.T) {
	s, ctx := sqltest.Database(t)
	room, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "log"})
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, workdata.Submission{SessionID: room.ID, Text: "keep"})
	sqltest.Require(t, err)
	w, err := s.Claim(ctx, "writer", time.Minute)
	sqltest.Require(t, err)
	input := []agent.Item{agent.Text("user", "drop"), agent.Text("user", "keep"), agent.Text("model", "end")}
	for i := range input {
		input[i].ID = fmt.Sprint(i + 1)
	}
	lease := job.Lease{JobID: w.ID, Owner: w.Owner, Generation: w.Generation}
	for i := range input {
		input[i].Seq = int64(i + 1)
	}
	sqltest.Require(t, s.Commit(ctx, lease, w.ID, input, agent.Checkpoint{ItemSeq: 3}))
	sqltest.Require(t, s.Commit(ctx, lease, w.ID, []agent.Item{{ID: "trim", Seq: 4, Replaces: []int64{1}}}, agent.Checkpoint{ItemSeq: 4}))
	sqltest.Require(t, s.Commit(ctx, lease, w.ID, nil, agent.Checkpoint{ItemSeq: 4}))
	_, items, ok, err := s.Load(ctx, w.ID)
	sqltest.Require(t, err)
	view := agent.View(items)
	if !ok || len(items) != 4 || len(view) != 2 || view[0].Seq != 2 || view[1].Seq != 3 || len(items[3].Replaces) != 1 || items[3].Replaces[0] != 1 {
		t.Fatal(items)
	}
}

func TestRunEditsPreserveStableIdentity(t *testing.T) {
	s, ctx := sqltest.Database(t)
	room, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "edits"})
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, workdata.Submission{SessionID: room.ID, Text: "start"})
	sqltest.Require(t, err)
	w, err := s.Claim(ctx, "writer", time.Minute)
	sqltest.Require(t, err)
	items := []agent.Item{agent.Text("user", "old"), agent.Text("model", "stable")}
	items[0].ID, items[1].ID = "first", "last"
	lease := job.Lease{JobID: w.ID, Owner: w.Owner, Generation: w.Generation}
	items[0].Seq = 1
	items[1].Seq = 2
	sqltest.Require(t, s.Commit(ctx, lease, w.ID, items, agent.Checkpoint{ItemSeq: 2}))
	items[0].SetText("edited")
	items[0].Seq = 3
	items[0].Replaces = []int64{1}
	sqltest.Require(t, s.Commit(ctx, lease, w.ID, items[:1], agent.Checkpoint{ItemSeq: 3}))
	sqltest.Require(t, s.Commit(ctx, lease, w.ID, nil, agent.Checkpoint{ItemSeq: 3}))
	_, log, _, err := s.Load(ctx, w.ID)
	sqltest.Require(t, err)
	active := agent.View(log)
	if len(log) != 3 || len(active) != 2 || active[0].Text() != "edited" || active[1].ID != "last" || active[0].Replaces[0] != 1 {
		t.Fatal(log)
	}
}

func TestRunCursorAndDomainLedger(t *testing.T) {
	s, ctx := sqltest.Database(t)
	room, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "typed"})
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, workdata.Submission{SessionID: room.ID, Text: "initial"})
	sqltest.Require(t, err)
	w, err := s.Claim(ctx, "typed", time.Minute)
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.RecordTrace(s, ctx, w, sqltest.RunFixture{Messages: []agent.Item{agent.Text("user", "initial")}, Rounds: 2, Final: "reviewed", Finalizing: true}))
	out, err := s.WorkByID(ctx, w.SessionID, w.ID)
	sqltest.Require(t, err)
	v := out.Resume
	if v.Cursor.Steps != 2 || !v.Cursor.Completed || !v.Cursor.Finalizing || len(v.Items) != 2 || v.Items[1].Text() != "reviewed" || len(v.Records) != 0 {
		t.Fatalf("unexpected cursor or shadow state %+v", v)
	}
	var cursor string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT checkpoint_json FROM work_executions WHERE work_id=?", w.ID).Scan(&cursor))
	var stored common.WorkCursor
	decoder := json.NewDecoder(strings.NewReader(cursor))
	decoder.DisallowUnknownFields()
	sqltest.Require(t, decoder.Decode(&stored))
	if stored.ItemSeq != 2 {
		t.Fatal(cursor)
	}
}
