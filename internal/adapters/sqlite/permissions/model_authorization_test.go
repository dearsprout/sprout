package permissions_test

import (
	"crypto/sha256"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestWebsiteAuthorizationUsesSavedPolicyWithoutModelScores(t *testing.T) {
	for _, tt := range []struct {
		rule      string
		sensitive bool
		want      permissions.Result
	}{
		{"", false, permissions.AskUser}, {permissions.Allow, false, permissions.Allow}, {permissions.Allow, true, permissions.AskUser}, {permissions.Deny, false, permissions.Deny}, {permissions.Ask, false, permissions.AskUser},
	} {
		t.Run(tt.rule, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			setLevel(t, s, ctx, permissions.LevelAsk)
			room, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "policy"})
			sqltest.Require(t, err)
			queued, err := s.Submit(ctx, workdata.Submission{SessionID: room.ID, Text: "read page"})
			sqltest.Require(t, err)
			sqltest.Require(t, sqltest.PrioritizeApprovalWork(ctx, s, queued.ID))
			work, err := s.Claim(ctx, "policy", time.Minute)
			sqltest.Require(t, err)
			a := permissions.Action{Key: "1:open", Navigation: true, Name: "browser.manage_windows", Origin: "https://example.org", WindowID: recorderr.NewID(), Sensitive: tt.sensitive, Arguments: `{"url":"https://example.org"}`, Digest: sha256.Sum256([]byte("bound-action"))}
			if tt.rule != "" {
				_, err = s.Pool.ExecContext(ctx, `INSERT INTO permission_sites(origin,site_id,mode) VALUES(?1,?2,?3)`, a.Origin, permissions.SiteID(a.Origin), tt.rule)
				sqltest.Require(t, err)
			}
			outcome, err := sqltest.Authorize(ctx, s, work, a)
			sqltest.Require(t, err)
			if outcome != tt.want {
				t.Fatal(outcome, tt.want)
			}
		})
	}
}
