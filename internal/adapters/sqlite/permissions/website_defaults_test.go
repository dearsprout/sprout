package permissions_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/security/approval"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestWebsiteDefaultsLifecycle(t *testing.T) {
	s, ctx := sqltest.Database(t)
	catalog := p.WebsiteCatalog{Version: "1", Rules: []p.WebsiteRule{{ID: "news", Origin: "https://news.example.com"}, {ID: "docs", Origin: "https://docs.example.com", IncludeSubdomains: true}}}
	install := func(c p.WebsiteCatalog, enabled bool) {
		t.Helper()
		sqltest.Require(t, s.ConfigureWebsiteDefaults(ctx, c, enabled, approval.MatchWebsiteDefault))
	}
	inventory := func() p.Inventory {
		t.Helper()
		v, e := s.PermissionInventory(ctx, p.Websites)
		sqltest.Require(t, e)
		return v
	}
	entry := func(origin string) p.Entry {
		t.Helper()
		for _, e := range inventory().Entries {
			if e.Title == origin {
				return e
			}
		}
		t.Fatal("missing", origin)
		return p.Entry{}
	}
	set := func(origin, mode string) {
		t.Helper()
		sqltest.Require(t, s.SetWebsitePermission(ctx, p.SiteID(origin), p.RuleChange{Revision: inventory().Revision, Mode: mode}))
	}
	install(catalog, true)
	initial := inventory()
	if len(initial.Entries) != 2 || initial.Group.PermissionCount != 2 {
		t.Fatal(initial)
	}
	if e := entry(catalog.Rules[0].Origin); e.Source != "system_default" || e.Mode != p.Allow || e.UserMode != "" {
		t.Fatal(e)
	}
	install(catalog, true)
	if inventory().Revision != initial.Revision {
		t.Fatal("same catalog changed revision")
	}
	no := false
	sqltest.Require(t, s.SetWebsitePermission(ctx, p.SiteID(catalog.Rules[0].Origin), p.RuleChange{Revision: inventory().Revision, DefaultEnabled: &no}))
	set(catalog.Rules[1].Origin, p.Deny)
	catalog.Version = "2"
	install(catalog, true)
	if e := entry(catalog.Rules[0].Origin); e.DefaultEnabled || e.Mode == p.Allow {
		t.Fatal("upgrade reenabled", e)
	}
	if e := entry(catalog.Rules[1].Origin); e.Mode != p.Deny || e.Source != "user" {
		t.Fatal("upgrade lost deny", e)
	}
	removed := catalog
	removed.Rules = catalog.Rules[1:]
	install(removed, true)
	install(catalog, true)
	if entry(catalog.Rules[0].Origin).DefaultEnabled {
		t.Fatal("readded rule lost tombstone")
	}
	sqltest.Require(t, s.ResetUserState(ctx))
	if entry(catalog.Rules[0].Origin).DefaultEnabled || entry(catalog.Rules[1].Origin).Mode != p.Deny {
		t.Fatal("assistant reset changed permissions")
	}
	sqltest.Require(t, s.ResetPermissionPolicy(ctx, inventory().Revision))
	if e := entry(catalog.Rules[0].Origin); !e.DefaultEnabled || e.Mode != p.Allow {
		t.Fatal("permission reset did not restore defaults", e)
	}
	install(catalog, false)
	if e := entry(catalog.Rules[0].Origin); e.DefaultEnabled || e.Mode == p.Allow {
		t.Fatal("disabled catalog still active", e)
	}
	set(catalog.Rules[0].Origin, p.Allow)
	if entry(catalog.Rules[0].Origin).Mode != p.Allow {
		t.Fatal("config switch disabled explicit user allow")
	}
}

func TestWebsiteDefaultsDispatchAndNavigation(t *testing.T) {
	s, ctx := sqltest.Database(t)
	c := p.WebsiteCatalog{Version: "1", Rules: []p.WebsiteRule{{ID: "news", Origin: "https://news.example.com", IncludeSubdomains: true}}}
	sqltest.Require(t, s.ConfigureWebsiteDefaults(ctx, c, true, approval.MatchWebsiteDefault))
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "defaults"})
	sqltest.Require(t, err)
	q, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "read public news"})
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, q.ID))
	w, err := s.Claim(ctx, "defaults", time.Minute)
	sqltest.Require(t, err)
	// Product background browsing uses the same dispatch with no human wait.
	w.BackgroundSilent = true
	a := p.Action{Category: p.Websites, Key: "one", Name: "browser.manage_windows", WindowID: recorderr.NewID(), Origin: "https://child.news.example.com", Navigation: true, Digest: sha256.Sum256([]byte("one"))}
	calls := 0
	d := approval.NewDispatcherWithReviewer(s, func(context.Context, p.WebsiteReview) (p.Result, error) { calls++; return p.AskUser, nil })
	got, err := d.PrepareDispatch(ctx, w, a, sqltest.Turn(json.RawMessage(`{"toolInFlight":"one"}`)))
	sqltest.Require(t, err)
	if got.Result != p.Allow || got.Reason != "system_default:news" || calls != 0 {
		t.Fatal(got, calls)
	}
	pending, err := s.Approvals(ctx, session.ID, "", 30)
	sqltest.Require(t, err)
	if len(pending.Pending) != 0 {
		t.Fatal("preset created approval")
	}
	f, _, err := s.ReadNavigationAuthority(ctx, session.ID, w.ID, a.WindowID, a.Origin)
	sqltest.Require(t, err)
	if approval.Evaluate(f, a) != p.Allow {
		t.Fatal("navigation did not reuse preset", f)
	}
	inv, err := s.PermissionInventory(ctx, p.Websites)
	sqltest.Require(t, err)
	sqltest.Require(t, s.SetWebsitePermission(ctx, p.SiteID(c.Rules[0].Origin), p.RuleChange{Revision: inv.Revision, Mode: p.Deny}))
	f, _, err = s.ReadDispatchFacts(ctx, w, a)
	sqltest.Require(t, err)
	if approval.Evaluate(f, a) != p.Deny {
		t.Fatal("domain deny did not block unattended child", f)
	}
	inv, err = s.PermissionInventory(ctx, p.Websites)
	sqltest.Require(t, err)
	sqltest.Require(t, s.SetWebsitePermission(ctx, p.SiteID(c.Rules[0].Origin), p.RuleChange{Revision: inv.Revision, Mode: p.Default}))
	inv, err = s.PermissionInventory(ctx, p.Websites)
	sqltest.Require(t, err)
	no := false
	sqltest.Require(t, s.SetWebsitePermission(ctx, p.SiteID(c.Rules[0].Origin), p.RuleChange{Revision: inv.Revision, DefaultEnabled: &no}))
	f, _, err = s.ReadDispatchFacts(ctx, w, a)
	sqltest.Require(t, err)
	if f.WindowGrant || f.DefaultRuleID != "" || approval.Evaluate(f, a) != p.AskUser {
		t.Fatal("disabled preset still granted", f)
	}
}
