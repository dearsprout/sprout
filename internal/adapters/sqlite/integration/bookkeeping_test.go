package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/features/goals"
	data "github.com/dearsprout/sprout/internal/features/goals/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// Real queue, model adapter and database. Hold inference open while the next
// user turn is committed. Only the previously observed prefix belongs to us.
func TestGoalBookkeepingAdvancesOnlyObservedPrefix(t *testing.T) {
	s, ctx := sqltest.Database(t)
	owner, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	sid := owner.ID
	sqltest.Require(t, s.SetSettings(ctx, sid, workdata.Settings{Followups: true, TimeZone: "UTC"}))
	now := time.Now().UTC()
	first := proactiveMessage(t, s, sid, "快递周五到", now)
	tick := func(at time.Time) { sqltest.Require(t, s.TickGoalBookkeeping(ctx, []string{"fixture"}, at)) }
	tick(now.Add(time.Minute))
	if _, err := s.Claim(ctx, "idle", time.Minute); !errors.Is(err, job.ErrNoWork) {
		t.Fatalf("chat debounce: %v", err)
	}
	tick(now.Add(3 * time.Minute))
	tick(now.Add(5 * time.Minute))
	evaluating, resume := make(chan struct{}, 1), make(chan struct{})
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Messages []struct{ Role, Content string }
			Tools    []json.RawMessage
		}
		if err := sqltest.DecodeModelFixture(r.Body, &input); err != nil || len(input.Tools) > 0 || len(input.Messages) != 2 {
			t.Errorf("unexpected observer input: %v", err)
			http.Error(w, "invalid", 400)
			return
		}
		system := input.Messages[0].Content
		is := func(step string) bool { return strings.Contains(system, promptdata.Block("goals/"+step)) }
		var out string
		switch {
		case is("reconcile"):
			if !strings.Contains(input.Messages[1].Content, first) {
				t.Error("missing user statement")
			}
			out = fmt.Sprintf(`{"candidates":[{"fact":"到货","evidence":[{"messageId":%q,"quote":"快递周五到"}]}]}`, first)
		case is("group"):
			out = `{"groups":[{"trackingKey":"parcel","title":"快递","indexes":[0]}]}`
		case is("evaluate"):
			evaluating <- struct{}{}
			select {
			case <-resume:
			case <-r.Context().Done():
				return
			}
			out = fmt.Sprintf(`{"body":"查看到货进度","summary":"预计周五到","activities":[{"body":"预计周五送达","evidence":[{"messageId":%q,"quote":"快递周五到"}]}]}`, first)
		case is("pulse"):
			out = fmt.Sprintf(`{"reviews":[{"id":%q,"summary":"预计周五送达","attentionKind":"new_information","nextDueAt":null}]}`, data.TrackingID("parcel"))
		default:
			t.Errorf("unexpected prompt: %.80s", system)
			http.Error(w, "invalid", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":%q}}]}`, out)
	}))
	defer model.Close()
	runtime := sqltest.NewRuntime(s, inference.Config{Endpoint: model.URL, Model: "fixture"}, nil, nil, nil, nil)
	run, cancel := context.WithTimeout(ctx, 12*time.Second)
	finished := make(chan error, 1)
	go func() { finished <- runtime.Run(run) }()
	defer func() { cancel(); sqltest.Require(t, <-finished) }()
	select {
	case <-evaluating:
	case <-run.Done():
		t.Fatal("independent work never reached evaluation")
	}
	second := proactiveMessage(t, s, sid, "对了，刚又收到通知", time.Now())
	close(resume)
	for {
		var completed int
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM work_items WHERE kind='goal_bookkeeping' AND status='completed'`).Scan(&completed))
		if completed == 1 {
			break
		}
		select {
		case <-run.Done():
			t.Fatal("uncommitted bookkeeping")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	snapshot, err := s.GoalSnapshot(ctx, sid)
	sqltest.Require(t, err)
	if len(snapshot.Tracking) != 1 || snapshot.Tracking[0].Summary != "预计周五送达" || snapshot.Tracking[0].AttentionKind != data.NewInformation {
		t.Fatal(snapshot)
	}
	created, err := s.CreateTrackingGoal(ctx, sid, data.Creation{Body: "同一快递"}, "parcel")
	sqltest.Require(t, err)
	if created.ID != snapshot.Tracking[0].ID || created.Body != "查看到货进度" {
		t.Fatal(created)
	}
	var cursor string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT message_id FROM goal_review_cursors JOIN messages ON through_event_seq=event_seq WHERE session_id=?`, sid).Scan(&cursor))
	if cursor != first {
		t.Fatalf("consumed later user input: %s", cursor)
	}
	tick(now.Add(8 * time.Minute))
	w, err := s.Claim(ctx, "next", time.Minute)
	sqltest.Require(t, err)
	l, err := s.LoadBookkeeping(ctx, w, time.Now())
	sqltest.Require(t, err)
	if len(l.Messages) != 1 || l.Messages[0].ID != second {
		t.Fatalf("unexpected next window %+v", l.Messages)
	}
	sqltest.Require(t, s.CommitBookkeeping(ctx, w, l, nil))
	tick(now.Add(11 * time.Minute))
	if _, err := s.Claim(ctx, "no-duplicate", time.Minute); !errors.Is(err, job.ErrNoWork) {
		t.Fatalf("duplicate job: %v", err)
	}
}

func TestGoalPrivateReviewAndConcurrentEdit(t *testing.T) {
	s, ctx := sqltest.Database(t)
	owner, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	sid := owner.ID
	sqltest.Require(t, s.SetSettings(ctx, sid, workdata.Settings{Followups: true, TimeZone: "UTC"}))
	now := time.Now().UTC()
	past := now.Add(-time.Minute)
	g, err := s.CreateTrackingGoal(ctx, sid, data.Creation{Body: "取件", FollowUpAt: &past}, "post")
	sqltest.Require(t, err)
	_, err = s.AppendGoalEntry(ctx, sid, g.ID, "", "凭码取件")
	sqltest.Require(t, err)
	other, err := s.CreateTrackingGoal(ctx, sid, data.Creation{Body: "行程"}, "trip")
	sqltest.Require(t, err)
	user, err := s.CreateGoal(ctx, sid, data.Creation{Body: "省钱"})
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, `UPDATE goals SET reviewed_at=? WHERE goal_id=?`, common.TimeBind(now), g.ID)
	sqltest.Require(t, err)
	claim := func(after time.Duration) (workdata.Work, error) {
		sqltest.Require(t, s.TickGoalBookkeeping(ctx, []string{"fixture"}, now.Add(after)))
		return s.Claim(ctx, "pulse", time.Minute)
	}
	w, err := claim(0)
	sqltest.Require(t, err)
	b := goals.Bookkeeper{Store: s, Observe: func(ctx context.Context, sys string, input any) (json.RawMessage, error) {
		payload, _ := json.Marshal(input)
		if !strings.Contains(sys, promptdata.Block("goals/pulse")) || !strings.Contains(string(payload), "凭码取件") {
			t.Fatalf("review did not receive recent entry: %s", payload)
		}
		title := "手动编辑"
		_, err := s.UpdateGoal(ctx, sid, other.ID, data.Change{Revision: other.Revision, Metadata: data.Metadata{Title: &title}})
		sqltest.Require(t, err)
		return json.RawMessage(fmt.Sprintf(`{"reviews":[
   {"id":%q,"summary":"已送达，待取件","attentionKind":"user_action_required","nextDueAt":"2030-01-02T18:00:00+08:00"},
   {"id":%q,"summary":"过期的复查","attentionKind":"new_information"},
   {"id":%q,"summary":"本月预算待定","title":"不要改","status":"completed","attentionKind":"new_information"}]}`, g.ID, other.ID, user.ID)), nil
	}}
	sqltest.Require(t, b.Execute(ctx, w))
	got, err := s.Goal(ctx, sid, g.ID)
	sqltest.Require(t, err)
	if got.FollowUpAt != nil || got.NextDueAt == nil || got.AttentionKind != data.ActionRequired || got.Status != data.Active {
		t.Fatal(got)
	}
	stale, err := s.Goal(ctx, sid, other.ID)
	sqltest.Require(t, err)
	if stale.Title != "手动编辑" || stale.Summary != other.Summary {
		t.Fatal(stale)
	}
	readonly, err := s.Goal(ctx, sid, user.ID)
	sqltest.Require(t, err)
	if readonly.Title != user.Title || readonly.Body != user.Body || readonly.Status != user.Status || readonly.AttentionKind != user.AttentionKind || readonly.Summary != "本月预算待定" {
		t.Fatal(readonly)
	}
	var writes int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM messages)+(SELECT count(*) FROM deliveries)`).Scan(&writes))
	if writes != 0 {
		t.Fatalf("review leaked %d messages", writes)
	}
	// The stale item remains eligible. Remove it to isolate the six-hour cadence.
	sqltest.Require(t, s.DeleteGoal(ctx, sid, other.ID, stale.Revision))
	if _, err := claim(5 * time.Hour); !errors.Is(err, job.ErrNoWork) {
		t.Fatalf("replayed private review: %v", err)
	}
	if _, err := claim(7 * time.Hour); err != nil {
		t.Fatal(err)
	}
}

func TestBookkeepingRejectsEditedEvidenceAndRevokedAccess(t *testing.T) {
	for _, change := range []string{"rewrite", "disable"} {
		t.Run(change, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			primary, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			sid := primary.ID
			sqltest.Require(t, s.SetSettings(ctx, sid, workdata.Settings{Followups: true, TimeZone: "UTC"}))
			id := proactiveMessage(t, s, sid, "周五去机场", time.Now().Add(-5*time.Minute))
			sqltest.Require(t, s.TickGoalBookkeeping(ctx, []string{"fixture"}, time.Now()))
			work, err := s.Claim(ctx, "bookkeeper", time.Minute)
			sqltest.Require(t, err)
			ledger, err := s.LoadBookkeeping(ctx, work, time.Now())
			sqltest.Require(t, err)
			if len(ledger.Messages) != 1 || ledger.Messages[0].ID != id {
				t.Fatal(ledger.Messages)
			}
			if change == "rewrite" {
				_, err = s.Pool.ExecContext(ctx, "UPDATE messages SET body='行程取消' WHERE message_id=?", id)
				sqltest.Require(t, err)
			} else {
				sqltest.Require(t, s.SetSettings(ctx, sid, workdata.Settings{Followups: false, TimeZone: "UTC"}))
			}
			if err := s.CommitBookkeeping(ctx, work, ledger, nil); !errors.Is(err, recorderr.ErrConflict) {
				t.Fatalf("committed stale prefix: %v", err)
			}
			var cursor int64
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT through_event_seq FROM goal_review_cursors WHERE session_id=?", sid).Scan(&cursor))
			if cursor != ledger.Cursor {
				t.Fatalf("skipped unprocessed message: %d", cursor)
			}
		})
	}
}
