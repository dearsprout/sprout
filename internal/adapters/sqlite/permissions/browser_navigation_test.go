package permissions_test

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	browser "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/security/approval"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestRedirectAuthorizationUsesSavedScopeAndRevocation(t *testing.T) {
	for _, decision := range []string{permissions.AllowAlways, permissions.AllowForTask, permissions.AllowAllWebForTask} {
		t.Run(decision, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "redirect"})
			sqltest.Require(t, err)
			q, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "read page"})
			sqltest.Require(t, err)
			sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, q.ID))
			work, err := s.Claim(ctx, "redirect", time.Minute)
			sqltest.Require(t, err)
			run, err := s.CreateBrowserRun(ctx, browser.Run{ID: recorderr.NewID(), SessionID: session.ID, WorkID: work.ID, Status: browser.Ready, Controller: browser.Assistant, ExpiresAt: time.Now().Add(time.Minute)})
			sqltest.Require(t, err)
			const origin = "https://cdn.example"
			check := func(sessionID, workID, window, host string, want bool) {
				t.Helper()
				ok, err := approval.NewDispatcher(s).BrowserNavigationAllowed(ctx, sessionID, workID, window, host)
				if err != nil && !errors.Is(err, browser.ErrBlocked) {
					t.Fatal(err)
				}
				if ok != want {
					t.Fatalf("navigation %s=%v want %v err=%v", host, ok, want, err)
				}
			}
			check(session.ID, work.ID, run.ID, origin, false)
			a := permissions.Action{Key: "1:navigate", Navigation: true, Name: "browser.act", WindowID: run.ID, Origin: origin, Summary: "Visit CDN", Digest: sha256.Sum256([]byte("redirect"))}
			out, err := sqltest.Authorize(ctx, s, work, a)
			sqltest.Require(t, err)
			if out != permissions.AskUser {
				t.Fatal(out)
			}
			approvals, err := s.Approvals(ctx, session.ID, "", 10)
			sqltest.Require(t, err)
			pending := approvals.Pending[0]
			_, err = s.DecideApproval(ctx, pending.ID, permissions.Decision{SessionID: session.ID, Revision: pending.Revision, Decision: decision})
			sqltest.Require(t, err)
			work, err = s.Claim(ctx, "redirect-resume", time.Minute)
			sqltest.Require(t, err)
			out, err = sqltest.Authorize(ctx, s, work, a)
			sqltest.Require(t, err)
			if out != permissions.Allow {
				t.Fatal(out)
			}
			check(session.ID, work.ID, run.ID, origin, true)
			check("other", work.ID, run.ID, origin, false)
			check(session.ID, "other", run.ID, origin, false)
			check(session.ID, work.ID, run.ID, "https://sibling.cdn.example", decision == permissions.AllowAllWebForTask)
			// Ordinary reads/typing/submission reuse permission, sensitive input does not.
			for i, name := range []string{"browser.observe", "browser.act", "browser.act"} {
				a.Key = fmt.Sprintf("%d:%s", i+2, name)
				a.Name = name
				a.Observe = i == 0
				a.Sensitive = false
				out, err = sqltest.Authorize(ctx, s, work, a)
				sqltest.Require(t, err)
				if out != permissions.Allow {
					t.Fatal("ordinary action re-asked", out)
				}
			}
			a.Key = "sensitive"
			a.Name = "browser.act"
			a.Observe = false
			a.Sensitive = true
			out, err = sqltest.Authorize(ctx, s, work, a)
			sqltest.Require(t, err)
			if out != permissions.AskUser {
				t.Fatal("sensitive action bypassed", out)
			}
			inventory, err := s.PermissionInventory(ctx, permissions.Websites)
			sqltest.Require(t, err)
			sqltest.Require(t, s.SetWebsitePermission(ctx, permissions.SiteID(origin), permissions.RuleChange{Revision: inventory.Revision, Mode: permissions.Deny}))
			check(session.ID, work.ID, run.ID, origin, true)
			setLevel(t, s, ctx, permissions.LevelAsk)
			check(session.ID, work.ID, run.ID, origin, false)
		})
	}
}

func TestNavigationFactsReadCurrentDefaults(t *testing.T) {
	s, ctx := sqltest.Database(t)
	snapshot, err := s.PermissionSnapshot(ctx)
	sqltest.Require(t, err)
	sqltest.Require(t, s.SetPermissionDefaults(ctx, permissions.DefaultsChange{Revision: snapshot.Revision, Websites: permissions.AskAlways, Connectors: permissions.AskAlways}))
	facts, owned, err := s.ReadNavigationAuthority(ctx, "unknown", "unknown", "unknown", "https://example.org")
	sqltest.Require(t, err)
	if owned || facts.Defaults.Websites != permissions.AskAlways || facts.Defaults.Connectors != permissions.AskAlways {
		t.Fatalf("stale or unscoped navigation facts: %+v owned=%v", facts, owned)
	}
}
