package permissions_test

import (
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/security/approval"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestSecurityManagementPendingCancellationIsScopedAndDurable(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "security"})
	sqltest.Require(t, err)
	q, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "read a public page"})
	sqltest.Require(t, err)
	sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, q.ID))
	w, err := s.Claim(ctx, "security-test", time.Minute)
	sqltest.Require(t, err)
	a := permissions.Action{Key: "1:test", Name: "browser.manage_windows", Navigation: true, WindowID: recorderr.NewID(), Origin: "https://fixture.example", Digest: sha256.Sum256([]byte("evidence"))}
	out, err := sqltest.Authorize(ctx, s, w, a)
	sqltest.Require(t, err)
	if out != permissions.AskUser {
		t.Fatal(out)
	}
	m := approval.NewManagement(s, s, s, s)
	list, err := m.Approvals(ctx, session.ID, "", 10)
	sqltest.Require(t, err)
	if len(list.Pending) != 1 {
		t.Fatal(list)
	}
	pending := list.Pending[0]
	if _, err := m.Get(ctx, "foreign", pending.ID); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatal("cross-session read", err)
	}
	if err := m.CancelPending(ctx, session.ID, pending.ID, pending.Revision+1); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatal("lost revision check", err)
	}
	sqltest.Require(t, m.CancelPending(ctx, session.ID, pending.ID, pending.Revision))
	sqltest.Require(t, m.CancelPending(ctx, session.ID, pending.ID, pending.Revision))
	got, err := m.Get(ctx, session.ID, pending.ID)
	sqltest.Require(t, err)
	if got.Status != permissions.Revoked {
		t.Fatal(got)
	}
	if _, err := m.DecideApproval(ctx, pending.ID, permissions.Decision{SessionID: session.ID, Revision: got.Revision, Decision: permissions.AllowOnce}); !errors.Is(err, recorderr.ErrConflict) {
		t.Fatal("cancelled approval revived", err)
	}
}
