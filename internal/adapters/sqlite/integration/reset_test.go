package integration_test

import (
	"errors"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
)

func TestResetUserStateRemovesCustodyAndSeedsFactoryData(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "private"})
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, `INSERT INTO permission_sites(origin,site_id,mode) VALUES ('https://saved.example','saved','allow'),('https://seen.example','seen',NULL)`)
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, `INSERT INTO browser_grants(session_id,browser_run_id,origin,expires_at) VALUES (?1,'old-run','https://saved.example',datetime('now','+1 hour'))`, session.ID)
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "secret"})
	sqltest.Require(t, err)
	work, err := s.Claim(ctx, "old-worker", time.Minute)
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, `INSERT INTO activity_threads(session_id,thread_id,presentation_json)
 VALUES(?,?,'{}')`, session.ID, work.ID)
	sqltest.Require(t, err)
	before, err := s.Events(ctx, session.ID, 0, 100)
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, `UPDATE permission_policy SET websites='ask_always'`)
	sqltest.Require(t, err)
	sqltest.Require(t, s.ResetUserState(ctx))
	if err := s.Finish(ctx, work, "late answer", ""); !errors.Is(err, job.ErrLease) {
		t.Fatalf("old writer = %v", err)
	}
	sessions, err := s.Sessions(ctx, "")
	sqltest.Require(t, err)
	if len(sessions) != 0 {
		t.Fatal(sessions)
	}
	for _, table := range []string{"work_items", "work_executions", "prompt_snapshots", "activity_threads", "activity_monitor_tasks", "artifacts", "ios_notifications", "browser_grants"} {
		var count int
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM `+table).Scan(&count))
		if count != 0 {
			t.Fatal(table, count)
		}
	}
	var sites int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM permission_sites`).Scan(&sites))
	if sites != 1 {
		t.Fatal("discovered site survived reset", sites)
	}
	var siteMode string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT mode FROM permission_sites WHERE origin='https://saved.example'`).Scan(&siteMode))
	if siteMode != "allow" {
		t.Fatal("saved website decision lost", siteMode)
	}
	var posts int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM feed_posts WHERE origin='intro'").Scan(&posts))
	if posts != 7 {
		t.Fatal(posts)
	}
	var policy string

	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT websites FROM permission_policy").Scan(&policy))
	if policy != "ask_always" {
		t.Fatal(policy)
	}
	next, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "fresh"})
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, workdata.Submission{SessionID: next.ID, Text: "new"})
	sqltest.Require(t, err)
	after, err := s.Events(ctx, next.ID, 0, 100)
	sqltest.Require(t, err)
	if len(before) == 0 || len(after) == 0 || after[0].Seq <= before[len(before)-1].Seq {
		t.Fatal("cursor reused", before, after)
	}
	sqltest.Require(t, s.ResetUserState(ctx))
}
