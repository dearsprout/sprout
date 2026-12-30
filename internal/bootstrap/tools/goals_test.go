package tools

import (
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"

	"context"
	"encoding/json"

	goalstools "github.com/dearsprout/sprout/internal/features/goals/tools"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"strings"
	"testing"
	"time"
)

type goalTestStore struct {
	Store
	goal    goalsdata.Goal
	goals   []goalsdata.Goal
	Entries []goalsdata.Entry
}

func (s *goalTestStore) Goal(context.Context, string, string) (goalsdata.Goal, error) {
	return s.goal, nil
}

func (s *goalTestStore) Goals(context.Context, string) ([]goalsdata.Goal, error) {
	return s.goals, nil
}

func (s *goalTestStore) GoalEntries(_ context.Context, _, _ string, cursor *goalsdata.Cursor) ([]goalsdata.Entry, error) {
	if cursor != nil && len(s.Entries) > 0 && cursor.ID == s.Entries[0].ID && cursor.At.Equal(s.Entries[0].At) {
		return s.Entries[1:], nil
	}
	return s.Entries, nil
}

func (s *goalTestStore) UpdateGoal(_ context.Context, _, _ string, change goalsdata.Change) (goalsdata.Goal, error) {
	if change.Revision != s.goal.Revision {
		return goalsdata.Goal{}, recorderr.ErrConflict
	}
	s.goal.Body = *change.Body
	s.goal.Revision++
	return s.goal, nil
}

func TestGoalToolsRespectARevisionFromTheRead(t *testing.T) {
	store := &goalTestStore{goal: goalsdata.Goal{ID: "goal", Source: goalsdata.UserGoal, Body: "newer result", Revision: 2}}
	r := New(store, nil, nil, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{SessionID: "session"}}
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"id":"goal","body":"stale edit","revision":1}`, Name: "goal.update"}}
	if result := r.Execute(t.Context(), work, call); !strings.Contains(result, "record changed") || store.goal.Body != "newer result" {
		t.Fatalf("stale update = %s, goal = %+v", result, store.goal)
	}
	call.Arguments = `{"id":"goal","body":"current edit","revision":2}`
	if result := r.Execute(t.Context(), work, call); !strings.Contains(result, "current edit") || store.goal.Revision != 3 {
		t.Fatalf("current update = %s, goal = %+v", result, store.goal)
	}
}

func TestGoalToolListStaysWithinResultBudget(t *testing.T) {
	long := strings.Repeat("<", goalsdata.MaxBodyBytes)
	input := []goalsdata.Goal{{Body: long}, {Body: long}, {Body: long}}
	data, err := json.Marshal(goalstools.GoalResultPage(input, 500<<10))
	if err != nil || len(data) > 500<<10 || len(data) < 300<<10 {
		t.Fatalf("goal page size = %d, %v", len(data), err)
	}
}

func TestGoalToolCanReadEntriesBesideALargeBody(t *testing.T) {
	large := strings.Repeat("<", goalsdata.MaxBodyBytes)
	at := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	store := &goalTestStore{
		goal: goalsdata.Goal{ID: "goal", Source: goalsdata.UserGoal, Body: large, Revision: 1},
		Entries: []goalsdata.Entry{{ID: "newest", At: at, Body: large},
			{ID: "older", At: at.Add(-time.Second), Body: large}},
	}
	r := New(store, nil, nil, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{SessionID: "session"}}
	read := func(args string) goalstools.GoalDetail {
		t.Helper()
		response := r.Execute(t.Context(), work, rttool.Call{ToolCall: llm.ToolCall{Arguments: args, Name: "goal.get"}})
		var detail goalstools.GoalDetail
		if err := json.Unmarshal([]byte(response), &detail); err != nil || detail.Entries == nil {
			t.Fatalf("invalid goal detail: %.200s (%v)", response, err)
		}
		return detail
	}
	first := read(`{"id":"goal"}`)
	if first.Goal == nil || first.Body != large || len(first.Entries) != 0 || !first.EntriesTruncated || first.Next != nil {
		t.Fatal("the result did not disclose that its progress entries were omitted")
	}
	entries := read(`{"id":"goal","entries_only":true}`)
	if !entries.EntriesTruncated || len(entries.Entries) != 1 || entries.Entries[0].Body != large || entries.Next == nil || entries.Next.ID != "newest" {
		t.Fatal("progress-only output did not include a continuation cursor")
	}
	older := read(`{"id":"goal","entries_only":true,"before_at":"2025-01-01T00:00:00Z","before_id":"newest"}`)
	if older.EntriesTruncated || len(older.Entries) != 1 || older.Entries[0].ID != "older" {
		t.Fatal("could not continue at the cursor")
	}
}

func TestGoalToolListPagesWholeBodiesAtWriteLimit(t *testing.T) {
	large := strings.Repeat("<", goalsdata.MaxBodyBytes)
	store := &goalTestStore{goals: []goalsdata.Goal{
		{ID: "first", Body: large}, {ID: "second", Body: large}, {ID: "third", Body: large},
	}}
	r := New(store, nil, nil, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{SessionID: "session"}}
	read := func(args string) (string, goalsdata.Goal) {
		t.Helper()
		response := r.Execute(t.Context(), work, rttool.Call{ToolCall: llm.ToolCall{Arguments: args, Name: "goal.list"}})
		var page struct {
			Goals  []goalsdata.Goal
			NextID string
		}
		if err := json.Unmarshal([]byte(response), &page); err != nil || len(page.Goals) != 1 {
			t.Fatalf("invalid page: %.100s (%v)", response, err)
		}
		return page.NextID, page.Goals[0]
	}
	first, _ := read(`{}`)
	next, second := read(`{"after_id":"first"}`)
	last, third := read(`{"after_id":"second"}`)
	if first != "first" || next != "second" || second.Body != large || last != "" || third.ID != "third" {
		t.Fatal("list did not return full records in order")
	}
}
