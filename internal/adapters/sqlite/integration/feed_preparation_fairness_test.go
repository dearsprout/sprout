package integration_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestR11BackgroundPreparationLeavesForegroundWorker(t *testing.T) {
	for _, kind := range []string{"feed", proactivitydata.WorkKind} {
		t.Run(kind, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			primary, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			add := func(kind string) workdata.Work {
				t.Helper()
				var w workdata.Work
				if kind == "feed" {
					r, e := s.SubmitFeedRun(ctx, feeddata.RunRequest{SessionID: primary.ID, Instruction: "Background draft", Model: "fixture"})
					sqltest.Require(t, e)
					w.ID = r.ID
					return w
				}
				sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
					return transaction.Submit(ctx, tx, workdata.Submission{ID: recorderr.NewID(), SessionID: primary.ID, Kind: kind, Text: "Private preparation", Model: "fixture"}, &w)
				}))
				return w
			}
			active := add(kind)
			claimed, err := s.Claim(ctx, "background", time.Minute)
			sqltest.Require(t, err)
			if claimed.ID != active.ID {
				t.Fatal("wrong initial background")
			}
			other := proactivitydata.WorkKind
			if kind == proactivitydata.WorkKind {
				other = "feed"
			}
			waiting := add(other)
			chat, err := s.Submit(ctx, workdata.Submission{SessionID: primary.ID, Kind: "chat", Text: "Respond now", Model: "fixture"})
			sqltest.Require(t, err)
			_, err = s.Pool.ExecContext(ctx, `UPDATE work_items SET priority=10000 WHERE work_id=?1`, waiting.ID)
			sqltest.Require(t, err)
			foreground, err := s.Claim(ctx, "foreground", time.Minute)
			sqltest.Require(t, err)
			if foreground.ID != chat.ID {
				t.Fatal("background occupied foreground worker")
			}
			sqltest.Require(t, s.Finish(ctx, foreground, "", ""))
			result := ""
			if kind == "feed" {
				result = `{"drafts":[]}`
				plan, e := s.FeedEditorialPlan(ctx, claimed)
				sqltest.Require(t, e)
				sqltest.SaveScopedEditorialCheckpoint(t, s, claimed, plan, map[string]any{})
			}
			sqltest.Require(t, s.Finish(ctx, claimed, result, ""))
			next, err := s.Claim(ctx, "next", time.Minute)
			sqltest.Require(t, err)
			if next.ID != waiting.ID {
				t.Fatal("waiting background failed to resume")
			}
		})
	}
}

func TestR11FeedChecksCurrentSourcesAndRejectsObsoleteCheckpoint(t *testing.T) {
	for _, change := range []string{"unchanged_legacy", "unchanged_current", "message", "delete", "goal", "generic"} {
		t.Run(change, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			primary, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			if change != "unchanged_legacy" {
				s.SetBackgroundContextSource(func() (proactivitydata.UserContext, error) {
					return proactivitydata.UserContext{Memory: "Prefer practical examples"}, nil
				})
			}
			id := proactiveMessage(t, s, primary.ID, "I am studying fiction.", time.Now().Add(-time.Hour))
			g, err := s.CreateGoal(ctx, primary.ID, goalsdata.Creation{Body: "Study fiction"})
			sqltest.Require(t, err)
			work := r10IndependentFeedCheckpoint(t, s, primary.ID, change == "unchanged_legacy")
			switch change {
			case "message":
				proactiveMessage(t, s, primary.ID, "No more fiction recommendations.", time.Now())
			case "delete":
				sqltest.Require(t, s.DeleteMessage(ctx, primary.ID, id))
			case "goal":
				status := goalsdata.Archived
				_, err = s.UpdateGoal(ctx, primary.ID, g.ID, goalsdata.Change{Revision: g.Revision, Status: &status})
				sqltest.Require(t, err)
			case "generic":
				sqltest.Require(t, s.SaveDesk(ctx, work, feeddata.Desk{Plan: json.RawMessage(`{"instruction":"Generic evergreen draft"}`)}))
				proactiveMessage(t, s, primary.ID, "Some changed context", time.Now())
			}
			finishErr := s.Finish(ctx, work, `{"drafts":[{"title":"Useful generic explanation","body":"A supported explanation","why":"Matches the brief"}]}`, "")
			if change == "generic" || change == "unchanged_legacy" {
				if !errors.Is(finishErr, recorderr.ErrInvalid) {
					t.Fatalf("unbound or obsolete feed accepted: %v", finishErr)
				}
			} else {
				sqltest.Require(t, finishErr)
			}
			var count int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM feed_posts WHERE feed_work_id=?1`, work.ID).Scan(&count))
			want := 0
			if change == "unchanged_current" || change == "message" || change == "delete" {
				want = 1
			}
			if count != want {
				t.Fatalf("published=%d want=%d", count, want)
			}
		})
	}
}
