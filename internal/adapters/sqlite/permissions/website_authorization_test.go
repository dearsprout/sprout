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

func TestWebsiteModelTimeoutParksAndHumanApprovalResumes(t *testing.T) {
	s, ctx := sqltest.Database(t)
	room, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "approval fallback"})
	sqltest.Require(t, err)
	queued, err := s.Submit(ctx, workdata.Submission{SessionID: room.ID, Text: "read public news"})
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, queued.ID))
	w, err := s.Claim(ctx, "website-review", time.Minute)
	sqltest.Require(t, err)
	a := p.Action{Key: "1:open", Name: "browser.manage_windows", WindowID: recorderr.NewID(), Origin: "https://example.org", Navigation: true, Digest: sha256.Sum256([]byte("same-action"))}
	calls := 0
	d := approval.NewDispatcherWithReviewer(s, func(context.Context, p.WebsiteReview) (p.Result, error) {
		calls++
		return p.AskUser, context.DeadlineExceeded
	})
	cp := json.RawMessage(`{"version":1,"toolInFlight":"fixture"}`)
	got, err := d.PrepareDispatch(ctx, w, a, sqltest.Turn(cp))
	sqltest.Require(t, err)
	if got.Result != p.AskUser || calls != 1 {
		t.Fatal(got, calls)
	}
	parked, err := s.WorkByID(ctx, room.ID, w.ID)
	sqltest.Require(t, err)
	if parked.State != "queued" || parked.Owner != "" || parked.WaitingApprovalID == "" {
		t.Fatal(parked)
	}
	list, err := s.Approvals(ctx, room.ID, "", 30)
	sqltest.Require(t, err)
	if len(list.Pending) != 1 {
		t.Fatal(list)
	}
	ap := list.Pending[0]
	decision, err := s.DecideApproval(ctx, ap.ID, p.Decision{SessionID: room.ID, Revision: ap.Revision, Decision: p.AllowAlways})
	sqltest.Require(t, err)
	w, err = s.Claim(ctx, "website-resume", time.Minute)
	sqltest.Require(t, err)
	got, err = d.PrepareDispatch(ctx, w, a, sqltest.Turn(cp))
	sqltest.Require(t, err)
	if got.Result != p.Allow || calls != 1 {
		t.Fatal(got, calls)
	}
	if got.Approval == nil || got.Approval.ID != ap.ID || got.Approval.Decision != p.AllowAlways || got.Approval.Action != ap.Action || !got.Approval.DecidedAt.Equal(decision.DecidedAt) || got.Approval.DecidedAt.IsZero() {
		t.Fatalf("missing consumed decision: %+v", got.Approval)
	}
	recovered, err := s.ConsumedApproval(ctx, w.SessionID, w.ID, a.Key)
	sqltest.Require(t, err)
	if recovered == nil || *recovered != *got.Approval {
		t.Fatal(recovered)
	}
	// The next action reuses the saved human rule, with no second model call.
	a.Key = "2:read"
	got, err = d.PrepareDispatch(ctx, w, a, sqltest.Turn(cp))
	sqltest.Require(t, err)
	if got.Result != p.Allow || calls != 1 || got.Approval != nil {
		t.Fatal(got, calls)
	}
	snapshot, err := s.PermissionSnapshot(ctx)
	sqltest.Require(t, err)
	sqltest.Require(t, s.SetWebsitePermission(ctx, p.SiteID(a.Origin), p.RuleChange{Revision: snapshot.Revision, Mode: p.Deny}))
	a.Key = "3:read"
	got, err = d.PrepareDispatch(ctx, w, a, sqltest.Turn(cp))
	sqltest.Require(t, err)
	if got.Result != p.Allow || calls != 1 {
		t.Fatal(got, calls)
	}
}

func TestWebsiteDenyDuringReviewAppliesAfterSwitchToAsk(t *testing.T) {
	s, ctx := sqltest.Database(t)
	room, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "live denial"})
	sqltest.Require(t, err)
	queued, err := s.Submit(ctx, workdata.Submission{SessionID: room.ID, Text: "read public news"})
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, queued.ID))
	w, err := s.Claim(ctx, "website-review", time.Minute)
	sqltest.Require(t, err)
	a := p.Action{Key: "1:open", Name: "browser.manage_windows", WindowID: recorderr.NewID(), Origin: "https://example.org", Navigation: true, Digest: sha256.Sum256([]byte("same-action"))}
	d := approval.NewDispatcherWithReviewer(s, func(ctx context.Context, _ p.WebsiteReview) (p.Result, error) {
		// This write would deadlock if model inference held the write transaction.
		_, err := s.Pool.ExecContext(ctx, `INSERT INTO permission_sites(origin,site_id,mode) VALUES(?1,?2,'deny')`, a.Origin, p.SiteID(a.Origin))
		sqltest.Require(t, err)
		setLevel(t, s, ctx, p.LevelAsk)
		return p.Allow, nil
	})
	got, err := d.PrepareDispatch(ctx, w, a, sqltest.Turn(json.RawMessage(`{"version":1,"toolInFlight":"fixture"}`)))
	sqltest.Require(t, err)
	if got.Result != p.Deny {
		t.Fatal(got)
	}
}

func TestWebsiteDOMReviewHumanResumeIsActionScoped(t *testing.T) {
	s, ctx := sqltest.Database(t)
	room, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "DOM review"})
	sqltest.Require(t, err)
	queued, err := s.Submit(ctx, workdata.Submission{SessionID: room.ID, Text: "read public news"})
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, queued.ID))
	w, err := s.Claim(ctx, "dom-review", time.Minute)
	sqltest.Require(t, err)
	const origin = "https://news.example.org"
	_, err = s.Pool.ExecContext(ctx, `INSERT INTO permission_sites(origin,site_id,mode) VALUES(?1,?2,'allow')`, origin, p.SiteID(origin))
	sqltest.Require(t, err)
	a := p.Action{Key: "1:sort", Name: "browser.act", WindowID: recorderr.NewID(), Origin: origin, ReviewRequired: true, Digest: sha256.Sum256([]byte("sort-target")), ReviewContext: &p.WebsiteContext{PageTitle: "News"}}
	calls := 0
	d := approval.NewDispatcherWithReviewer(s, func(_ context.Context, v p.WebsiteReview) (p.Result, error) {
		calls++
		if v.Context == nil {
			t.Fatal("missing DOM context")
		}
		return p.AskUser, nil
	})
	cp := json.RawMessage(`{"version":1,"toolInFlight":"fixture"}`)
	got, err := d.PrepareDispatch(ctx, w, a, sqltest.Turn(cp))
	sqltest.Require(t, err)
	if got.Result != p.AskUser || calls != 1 {
		t.Fatal("site grant bypassed DOM review", got, calls)
	}
	list, err := s.Approvals(ctx, room.ID, "", 30)
	sqltest.Require(t, err)
	if len(list.Pending) != 1 || len(list.Pending[0].AllowedDecisions) != 2 {
		t.Fatal(list)
	}
	ap := list.Pending[0]
	_, err = s.DecideApproval(ctx, ap.ID, p.Decision{SessionID: room.ID, Revision: ap.Revision, Decision: p.AllowOnce})
	sqltest.Require(t, err)
	w, err = s.Claim(ctx, "dom-resume", time.Minute)
	sqltest.Require(t, err)
	got, err = d.PrepareDispatch(ctx, w, a, sqltest.Turn(cp))
	sqltest.Require(t, err)
	if got.Result != p.Allow || calls != 1 {
		t.Fatal("human approval failed to resume", got, calls)
	}
	a.Key = "2:other"
	a.Digest = sha256.Sum256([]byte("other-target"))
	got, err = d.PrepareDispatch(ctx, w, a, sqltest.Turn(cp))
	sqltest.Require(t, err)
	if got.Result != p.AskUser || calls != 2 {
		t.Fatal("one action approval leaked into another target", got, calls)
	}
}

func TestBackgroundApprovalNeverParksForHuman(t *testing.T) {
	s, ctx := sqltest.Database(t)
	room, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "background news"})
	sqltest.Require(t, err)
	queued, err := s.Submit(ctx, workdata.Submission{SessionID: room.ID, Text: "read public news"})
	sqltest.Require(t, err)
	_, err = s.Pool.ExecContext(ctx, `UPDATE work_items SET metadata_json=json_set(metadata_json,'$.backgroundSilent',json('true')) WHERE work_id=?1`, queued.ID)
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, queued.ID))
	w, err := s.Claim(ctx, "background-review", time.Minute)
	sqltest.Require(t, err)
	if !w.BackgroundSilent {
		t.Fatal("fixture not background")
	}
	a := p.Action{Key: "1:open", Name: "browser.manage_windows", WindowID: recorderr.NewID(), Origin: "https://example.org", Navigation: true, Digest: sha256.Sum256([]byte("background-action"))}
	d := approval.NewDispatcherWithReviewer(s, func(context.Context, p.WebsiteReview) (p.Result, error) { return p.AskUser, context.DeadlineExceeded })
	cp := json.RawMessage(`{"version":1,"toolInFlight":"fixture"}`)
	got, err := d.PrepareDispatch(ctx, w, a, sqltest.Turn(cp))
	sqltest.Require(t, err)
	if got.Result != p.Deny {
		t.Fatal(got)
	}
	list, err := s.Approvals(ctx, room.ID, "", 30)
	sqltest.Require(t, err)
	if len(list.Pending) != 0 {
		t.Fatal("background created human approval", list)
	}
	current, err := s.WorkByID(ctx, room.ID, w.ID)
	sqltest.Require(t, err)
	if current.State != "running" || current.WaitingApprovalID != "" {
		t.Fatal("background parked", current)
	}
	_, err = s.Pool.ExecContext(ctx, `INSERT INTO permission_sites(origin,site_id,mode) VALUES(?1,?2,'allow') ON CONFLICT(site_id) DO UPDATE SET mode='allow'`, a.Origin, p.SiteID(a.Origin))
	sqltest.Require(t, err)
	a.Key = "2:read"
	got, err = d.PrepareDispatch(ctx, w, a, sqltest.Turn(cp))
	sqltest.Require(t, err)
	if got.Result != p.Allow {
		t.Fatal("saved grant not reused", got)
	}
	_, err = s.Pool.ExecContext(ctx, `UPDATE permission_sites SET mode='deny' WHERE origin=?1`, a.Origin)
	sqltest.Require(t, err)
	a.Key = "3:read"
	got, err = d.PrepareDispatch(ctx, w, a, sqltest.Turn(cp))
	sqltest.Require(t, err)
	if got.Result != p.Deny {
		t.Fatal("saved deny bypassed", got)
	}
}

func TestUnattendedWebsiteReviewResults(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result p.Result
		err    error
		reason string
	}{
		{"permit", p.Allow, nil, ""}, {"deny", p.Deny, nil, "website_review_denied"},
		{"invalid", p.AskUser, nil, "website_review_failed"}, {"timeout", p.Allow, context.DeadlineExceeded, "website_review_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			room, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "scheduled"})
			sqltest.Require(t, err)
			sub, err := s.Submit(ctx, workdata.Submission{SessionID: room.ID, Text: "read news"})
			sqltest.Require(t, err)
			work := sqltest.ClaimDelegationFixture(t, s, ctx, sub.ID)
			work.Scheduled = true
			a := p.Action{Key: "1:web", Name: "browser.manage_windows", Navigation: true, WindowID: recorderr.NewID(), Origin: "https://fixture.example.org", Digest: sha256.Sum256([]byte("fixture"))}
			d := approval.NewDispatcherWithReviewer(s, func(_ context.Context, in p.WebsiteReview) (p.Result, error) {
				if !in.Unattended {
					t.Fatal("scheduled prompt missing")
				}
				return tc.result, tc.err
			})
			out, err := d.PrepareDispatch(ctx, work, a, sqltest.Turn(json.RawMessage(`{"toolInFlight":"web"}`)))
			sqltest.Require(t, err)
			if tc.reason == "" && out.Result != p.Allow || tc.reason != "" && (out.Result != p.Deny || out.Reason != tc.reason) {
				t.Fatal(out)
			}
			list, err := s.Approvals(ctx, room.ID, "", 10)
			sqltest.Require(t, err)
			if len(list.Pending) != 0 {
				t.Fatal("unexpected card")
			}
		})
	}
}
