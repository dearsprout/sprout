package permissions_test

import (
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/security/approval"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestBrowserScopeDecisionsIsolationAndRevocation(t *testing.T) {
	for _, decision := range []string{permissions.AllowForTask, permissions.AllowAllWebForTask, permissions.AllowAlways} {
		t.Run(decision, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "scope"})
			sqltest.Require(t, err)
			queued, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "read websites"})
			sqltest.Require(t, err)
			sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, queued.ID))
			work, err := s.Claim(ctx, "scope", time.Minute)
			sqltest.Require(t, err)
			a := permissions.Action{Key: "1:open", Navigation: true, Name: "browser.manage_windows", WindowID: recorderr.NewID(), Origin: "https://first.example", Summary: "Visit", Digest: sha256.Sum256([]byte("action"))}
			outcome, err := sqltest.Authorize(ctx, s, work, a)
			sqltest.Require(t, err)
			if outcome != permissions.AskUser {
				t.Fatal(outcome)
			}
			pending, err := s.Approvals(ctx, session.ID, "", 30)
			sqltest.Require(t, err)
			item := pending.Pending[0]
			if _, err := s.DecideApproval(ctx, item.ID, permissions.Decision{SessionID: "other", Revision: item.Revision, Decision: decision}); !errors.Is(err, recorderr.ErrNotFound) {
				t.Fatal(err)
			}
			_, err = s.DecideApproval(ctx, item.ID, permissions.Decision{SessionID: session.ID, Revision: item.Revision, Decision: decision})
			sqltest.Require(t, err)
			work, err = s.Claim(ctx, "scope-resume", time.Minute)
			sqltest.Require(t, err)
			outcome, err = sqltest.Authorize(ctx, s, work, a)
			sqltest.Require(t, err)
			if outcome != permissions.Allow {
				t.Fatal(outcome)
			}
			a.Key = "2:newwindow"
			a.WindowID = recorderr.NewID()
			outcome, err = sqltest.Authorize(ctx, s, work, a)
			sqltest.Require(t, err)
			if outcome != permissions.Allow {
				t.Fatal("same site scope not reused", outcome)
			}
			if decision == permissions.AllowAllWebForTask {
				a.Key = "3:otherhost"
				a.Origin = "https://second.example"
				outcome, err = sqltest.Authorize(ctx, s, work, a)
				sqltest.Require(t, err)
				if outcome != permissions.Allow {
					t.Fatal(outcome)
				}
			}
			if decision == permissions.AllowAlways {
				inventory, err := s.PermissionInventory(ctx, permissions.Websites)
				sqltest.Require(t, err)
				sqltest.Require(t, s.SetWebsitePermission(ctx, permissions.SiteID(a.Origin), permissions.RuleChange{Revision: inventory.Revision, Mode: permissions.Ask}))
			} else {
				list, err := s.BrowserGrants(ctx, session.ID)
				sqltest.Require(t, err)
				if len(list.Grants) != 1 {
					t.Fatal(list)
				}
				other, err := s.BrowserGrants(ctx, "other")
				sqltest.Require(t, err)
				if len(other.Grants) != 0 {
					t.Fatal("cross-session grant exposed")
				}
				sqltest.Require(t, s.RevokeBrowserGrant(ctx, session.ID, list.Grants[0].ID, list.Revision))
			}
			// New window prevents a single-use read grant from masking revocation.
			a.Key = "4:after-revoke"
			a.WindowID = recorderr.NewID()
			outcome, err = sqltest.Authorize(ctx, s, work, a)
			sqltest.Require(t, err)
			if outcome != permissions.AskUser {
				t.Fatal("revoked grant reused", outcome)
			}
		})
	}
}

func TestSensitiveApprovalCannotGrantStandingBrowserAccess(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "sensitive"})
	sqltest.Require(t, err)
	q, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "act"})
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, q.ID))
	w, err := s.Claim(ctx, "sensitive", time.Minute)
	sqltest.Require(t, err)
	a := permissions.Action{Key: "1:type", Name: "browser.act", Sensitive: true, WindowID: recorderr.NewID(), Origin: "https://first.example", Digest: sha256.Sum256([]byte("sensitive"))}
	_, err = sqltest.Authorize(ctx, s, w, a)
	sqltest.Require(t, err)
	p, err := s.Approvals(ctx, session.ID, "", 30)
	sqltest.Require(t, err)
	_, err = s.DecideApproval(ctx, p.Pending[0].ID, permissions.Decision{SessionID: session.ID, Revision: p.Pending[0].Revision, Decision: permissions.AllowAlways})
	if !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatal("standing input permission accepted", err)
	}
}

func TestTaskWebGrantDoesNotCrossWorkOrOverrideSensitiveAndDenied(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "scope"})
	sqltest.Require(t, err)
	first, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "first"})
	sqltest.Require(t, err)
	second, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "second"})
	sqltest.Require(t, err)
	tx, err := s.BeginTx(ctx, nil)
	sqltest.Require(t, err)
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO browser_task_grants(grant_id,session_id,work_id,origin) VALUES('grant',?1,?2,'*')`, session.ID, first.ID)
	sqltest.Require(t, err)
	a := permissions.Action{Navigation: true, Name: "browser.manage_windows", Origin: "https://example.com", WindowID: "window"}
	_, err = tx.ExecContext(ctx, `INSERT INTO permission_sites(origin,site_id) VALUES(?,?)`, a.Origin, permissions.SiteID(a.Origin))
	sqltest.Require(t, err)
	check := func(work string, sensitive bool, want permissions.Result) {
		t.Helper()
		a.Sensitive = sensitive
		f := permissions.Facts{Defaults: permissions.Defaults{Level: permissions.LevelAsk, Websites: permissions.AskNewSites}}
		sqltest.Require(t, transaction.ReadWebsiteFacts(ctx, tx, session.ID, work, a.Origin, a.WindowID, false, &f, nil))
		got := approval.Evaluate(f, a)
		if got != want {
			t.Fatalf("got %v want %v", got, want)
		}
	}
	check(first.ID, false, permissions.Allow)
	check(second.ID, false, permissions.AskUser)
	check(first.ID, true, permissions.AskUser)
	_, err = tx.ExecContext(ctx, `UPDATE permission_sites SET mode='deny' WHERE origin=?1`, a.Origin)
	sqltest.Require(t, err)
	check(first.ID, false, permissions.Deny)
	_, err = tx.ExecContext(ctx, `UPDATE permission_sites SET mode=NULL WHERE origin=?1`, a.Origin)
	sqltest.Require(t, err)
	_, err = tx.ExecContext(ctx, `UPDATE work_items SET status='completed' WHERE work_id=?1`, first.ID)
	sqltest.Require(t, err)
	check(first.ID, false, permissions.AskUser)
}
