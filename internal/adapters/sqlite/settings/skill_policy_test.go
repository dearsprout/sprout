package settings_test

import (
	"errors"
	"os"
	"slices"
	"testing"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestSkillPolicyPersistence(t *testing.T) {
	s, ctx := sqltest.Database(t)
	id := recorderr.NewID()
	t.Run("save and replace", func(t *testing.T) {
		absent, err := s.SkillPolicy(ctx, id)
		sqltest.Require(t, err)
		if !absent.Enabled || absent.Revision != 0 || len(absent.Grants) != 0 || absent.GrantVersion != "" {
			t.Fatalf("default policy = %+v", absent)
		}
		if _, err := s.SaveSkillPolicy(ctx, id, skills.Policy{}, 1); !errors.Is(err, recorderr.ErrConflict) {
			t.Fatalf("update of absent policy = %v", err)
		}
		initial, err := s.SaveSkillPolicy(ctx, id, skills.Policy{Enabled: false}, 0)
		sqltest.Require(t, err)
		if initial.Enabled || initial.Revision != 1 || len(initial.Grants) != 0 {
			t.Fatalf("initial policy = %+v", initial)
		}
		update := skills.Policy{Enabled: true, GrantVersion: "version-one", Grants: []string{"local_resources"}}
		updated, err := s.SaveSkillPolicy(ctx, id, update, initial.Revision)
		sqltest.Require(t, err)
		if !updated.Enabled || updated.Revision != 2 || updated.GrantVersion != update.GrantVersion || !slices.Equal(updated.Grants, update.Grants) {
			t.Fatalf("updated policy = %+v", updated)
		}
		if _, err := s.SaveSkillPolicy(ctx, id, initial, initial.Revision); !errors.Is(err, recorderr.ErrConflict) {
			t.Fatalf("stale update = %v", err)
		}
	})
	t.Run("reopen and revoke", func(t *testing.T) {
		s.Close()
		reopened, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
		sqltest.Require(t, err)
		defer reopened.Close()
		s = reopened
		policies, err := s.SkillPolicies(ctx)
		sqltest.Require(t, err)
		persisted, ok := policies[id]
		if !ok || !persisted.Enabled || persisted.Revision != 2 || persisted.GrantVersion != "version-one" || !slices.Equal(persisted.Grants, []string{"local_resources"}) {
			t.Fatalf("reopened policy = %+v, found = %v", persisted, ok)
		}
		persisted.Grants = nil
		persisted.GrantVersion = ""
		revoked, err := s.SaveSkillPolicy(ctx, id, persisted, persisted.Revision)
		sqltest.Require(t, err)
		if !revoked.Enabled || revoked.Revision != 3 || revoked.GrantVersion != "" || len(revoked.Grants) != 0 {
			t.Fatalf("revoked policy = %+v", revoked)
		}
	})
}

func TestSkillPolicyConcurrentCompareAndSwap(t *testing.T) {
	s, ctx := sqltest.Database(t)
	id := recorderr.NewID()
	for _, expected := range []int64{0, 1} {
		type result struct {
			saved skills.Policy
			err   error
		}
		start := make(chan struct{})
		results := make(chan result, 2)
		for _, enabled := range []bool{false, true} {
			go func() {
				<-start
				saved, err := s.SaveSkillPolicy(ctx, id, skills.Policy{Enabled: enabled}, expected)
				results <- result{saved: saved, err: err}
			}()
		}
		close(start)
		var winner skills.Policy
		successes, conflicts := 0, 0
		for range cap(results) {
			got := <-results
			switch {
			case got.err == nil:
				winner = got.saved
				successes++
			case errors.Is(got.err, recorderr.ErrConflict):
				conflicts++
			default:
				t.Fatal(got.err)
			}
		}
		if successes != 1 || conflicts != 1 || winner.Revision != expected+1 {
			t.Fatalf("revision %d: %d successes, %d conflicts, winner %+v", expected, successes, conflicts, winner)
		}
		final, err := s.SkillPolicy(ctx, id)
		sqltest.Require(t, err)
		if final.Revision != winner.Revision || final.Enabled != winner.Enabled {
			t.Fatalf("persisted policy = %+v, winning write = %+v", final, winner)
		}
	}
}
