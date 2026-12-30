package settings_test

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	chatstore "github.com/dearsprout/sprout/internal/adapters/sqlite/chat"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
)

func TestAvatarPatchesAndRevisions(t *testing.T) {
	s, ctx := sqltest.Database(t)
	var exists bool
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM avatar_state WHERE singleton)").Scan(&exists))
	if exists {
		t.Fatal("avatar integration test requires an isolated database with no configured avatar")
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if _, err := s.Pool.ExecContext(cleanup, "DELETE FROM avatar_state WHERE singleton"); err != nil {
			t.Errorf("remove test avatar: %v", err)
		}
	})

	empty := ""
	initial, err := s.UpdateAvatar(ctx, identitydata.AvatarUpdate{ImagePath: &empty})
	sqltest.Require(t, err)
	if initial != (identitydata.AvatarState{}) {
		t.Fatalf("default avatar = %+v", initial)
	}

	stem, day, night, override := "original", "avatars/day.png", "avatars/night.png", "#123456"
	originalTheme := "#112233"
	configured, err := s.UpdateAvatar(ctx, identitydata.AvatarUpdate{
		ActiveStem: &stem, ChatThemeColor: &originalTheme, ImagePath: &day, DarkmodeImagePath: &night, ChatThemeColorOverride: &override,
	})
	sqltest.Require(t, err)
	if configured.Revision != 1 || configured.UpdatedAtMS <= 0 || configured.ActiveStem != stem ||
		configured.ImagePath != day || !chatstore.SameString(configured.DarkmodeImagePath, &night) ||
		!chatstore.SameString(configured.ChatThemeColorOverride, &override) {
		t.Fatalf("configured avatar = %+v", configured)
	}
	newNight := "avatars/replacement-night.png"
	nightOnly, err := s.UpdateAvatar(ctx, identitydata.AvatarUpdate{DarkmodeImagePath: &newNight})
	sqltest.Require(t, err)
	if nightOnly.Revision != 2 || nightOnly.ImagePath != day || !chatstore.SameString(nightOnly.DarkmodeImagePath, &newNight) {
		t.Fatalf("updated dark avatar = %+v", nightOnly)
	}
	newDay := "avatars/replacement-day.png"
	theme := "#c8e0f8"
	replaced, err := s.UpdateAvatar(ctx, identitydata.AvatarUpdate{ImagePath: &newDay, ChatThemeColor: &theme})
	sqltest.Require(t, err)
	if nightOnly.ChatThemeColor == nil || *nightOnly.ChatThemeColor != "#112233" {
		t.Fatal("dark image changed theme")
	}
	if replaced.Revision != 3 || replaced.ImagePath != newDay || replaced.ActiveStem != stem ||
		replaced.DarkmodeImagePath != nil || !chatstore.SameString(replaced.ChatThemeColor, &theme) ||
		!chatstore.SameString(replaced.ChatThemeColorOverride, &override) {
		t.Fatalf("replaced avatar = %+v", replaced)
	}
	cleared, err := s.UpdateAvatar(ctx, identitydata.AvatarUpdate{ChatThemeColorOverride: &empty})
	sqltest.Require(t, err)
	if cleared.Revision != 4 || cleared.ChatThemeColorOverride != nil {
		t.Fatalf("cleared color = %+v", cleared)
	}
	repeated, err := s.UpdateAvatar(ctx, identitydata.AvatarUpdate{ImagePath: &newDay, ChatThemeColorOverride: &empty})
	sqltest.Require(t, err)
	if repeated.Revision != cleared.Revision || repeated.UpdatedAtMS != cleared.UpdatedAtMS {
		t.Fatalf("unchanged values bumped revision: %+v", repeated)
	}

	const writers = 8
	type result struct {
		avatar identitydata.AvatarState
		err    error
	}
	results := make(chan result, writers)
	for index := range writers {
		go func() {
			value := fmt.Sprintf("parallel-%d", index)
			avatar, err := s.UpdateAvatar(ctx, identitydata.AvatarUpdate{ActiveStem: &value})
			results <- result{avatar, err}
		}()
	}
	revisions := make([]int64, 0, writers)
	for range writers {
		item := <-results
		sqltest.Require(t, item.err)
		if item.avatar.ImagePath != newDay || !chatstore.SameString(item.avatar.ChatThemeColor, &theme) {
			t.Fatalf("partial update discarded unrelated fields: %+v", item.avatar)
		}
		revisions = append(revisions, item.avatar.Revision)
	}
	slices.Sort(revisions)
	for index, revision := range revisions {
		if want := cleared.Revision + int64(index) + 1; revision != want {
			t.Fatalf("revisions = %v, wanted consecutive updates after %d", revisions, cleared.Revision)
		}
	}
	final, err := s.Avatar(ctx)
	sqltest.Require(t, err)
	if final.Revision != cleared.Revision+writers || final.ImagePath != newDay {
		t.Fatalf("persisted avatar = %+v", final)
	}
}

func TestWorkingAvatarSharesAppearanceRevision(t *testing.T) {
	s, ctx := sqltest.Database(t)
	var exists bool
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM avatar_state WHERE singleton)").Scan(&exists))
	if exists {
		t.Fatal("avatar integration test requires an isolated database with no configured avatar")
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if _, err := s.Pool.ExecContext(cleanup, "DELETE FROM avatar_state WHERE singleton"); err != nil {
			t.Errorf("remove test avatar: %v", err)
		}
	})

	empty, light, dark, normal := "", "assets/avatar/working-light.png", "assets/avatar/working-dark.png", "assets/avatar/ordinary.png"
	initial, err := s.UpdateAvatar(ctx, identitydata.AvatarUpdate{WorkingImagePath: &empty})
	sqltest.Require(t, err)
	if initial != (identitydata.AvatarState{}) {
		t.Fatalf("clearing an unset working image initialized an avatar: %+v", initial)
	}
	initial, err = s.UpdateAvatar(ctx, identitydata.AvatarUpdate{WorkingImagePath: &light})
	sqltest.Require(t, err)
	if initial.Revision != 1 || initial.ImagePath != "" || !chatstore.SameString(initial.WorkingImagePath, &light) {
		t.Fatalf("working-only avatar: %+v", initial)
	}

	peer, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer peer.Close()
	type result struct {
		avatar identitydata.AvatarState
		err    error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	go func() {
		<-start
		avatar, err := s.UpdateAvatar(ctx, identitydata.AvatarUpdate{ImagePath: &normal})
		results <- result{avatar, err}
	}()
	go func() {
		<-start
		avatar, err := peer.UpdateAvatar(ctx, identitydata.AvatarUpdate{WorkingDarkmodeImagePath: &dark})
		results <- result{avatar, err}
	}()
	close(start)
	var revisions []int64
	for range 2 {
		item := <-results
		sqltest.Require(t, item.err)
		if !chatstore.SameString(item.avatar.WorkingImagePath, &light) {
			t.Fatalf("partial update lost the light working image: %+v", item.avatar)
		}
		revisions = append(revisions, item.avatar.Revision)
	}
	slices.Sort(revisions)
	if !slices.Equal(revisions, []int64{2, 3}) {
		t.Fatalf("ordinary and working updates received distinct revision sequences: %v", revisions)
	}
	current, err := peer.Avatar(ctx)
	sqltest.Require(t, err)
	if current.ImagePath != normal || !chatstore.SameString(current.WorkingImagePath, &light) || !chatstore.SameString(current.WorkingDarkmodeImagePath, &dark) {
		t.Fatalf("updates lost fields: %+v", current)
	}

	unchanged, err := s.UpdateAvatar(ctx, identitydata.AvatarUpdate{WorkingImagePath: &light, WorkingDarkmodeImagePath: &dark})
	sqltest.Require(t, err)
	if unchanged.Revision != current.Revision || unchanged.UpdatedAtMS != current.UpdatedAtMS {
		t.Fatalf("unchanged slots advanced the revision: %+v", unchanged)
	}

	_, err = s.Pool.ExecContext(ctx, `CREATE TRIGGER test_block_avatar_revision BEFORE UPDATE ON avatar_state WHEN NEW.revision>=4 BEGIN SELECT RAISE(ABORT,'controlled avatar revision failure'); END`)
	sqltest.Require(t, err)
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if _, err := s.Pool.ExecContext(cleanup, `DROP TRIGGER IF EXISTS test_block_avatar_revision`); err != nil {
			t.Errorf("remove test revision constraint: %v", err)
		}
	})
	if _, err := s.UpdateAvatar(ctx, identitydata.AvatarUpdate{WorkingDarkmodeImagePath: &empty}); err == nil {
		t.Fatal("working update succeeded after the revision write was rejected")
	}
	rolledBack, err := peer.Avatar(ctx)
	sqltest.Require(t, err)
	if rolledBack.Revision != current.Revision || !chatstore.SameString(rolledBack.WorkingDarkmodeImagePath, &dark) {
		t.Fatalf("working slot changed despite rollback: %+v", rolledBack)
	}
	_, err = s.Pool.ExecContext(ctx, `DROP TRIGGER test_block_avatar_revision`)
	sqltest.Require(t, err)

	cleared, err := s.UpdateAvatar(ctx, identitydata.AvatarUpdate{WorkingImagePath: &empty, WorkingDarkmodeImagePath: &empty})
	sqltest.Require(t, err)
	if cleared.Revision != 4 || cleared.ImagePath != normal || cleared.WorkingImagePath != nil || cleared.WorkingDarkmodeImagePath != nil {
		t.Fatalf("working clear changed the ordinary image: %+v", cleared)
	}
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM avatar_working_state)").Scan(&exists))
	if exists {
		t.Fatal("clearing both slots left a working image row")
	}
}

func TestAvatarResetRestoresEmptyPersistentState(t *testing.T) {
	s, ctx := sqltest.Database(t)
	light, dark, working, workingDark, stem := "assets/avatar/light.webp", "assets/avatar/dark.webp", "assets/avatar/work.webp", "assets/avatar/work-dark.webp", "custom"
	_, err := s.UpdateAvatar(ctx, identitydata.AvatarUpdate{ActiveStem: &stem, ImagePath: &light, DarkmodeImagePath: &dark, WorkingImagePath: &working, WorkingDarkmodeImagePath: &workingDark})
	sqltest.Require(t, err)
	empty := ""
	reset, err := s.UpdateAvatar(ctx, identitydata.AvatarUpdate{ActiveStem: &empty, ImagePath: &empty, DarkmodeImagePath: &empty, WorkingImagePath: &empty, WorkingDarkmodeImagePath: &empty})
	sqltest.Require(t, err)
	if reset.Revision != 2 || reset.ImagePath != "" || reset.ActiveStem != "" || reset.WorkingImagePath != nil || reset.WorkingDarkmodeImagePath != nil || reset.DarkmodeImagePath != nil {
		t.Fatal(reset)
	}
	peer, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer peer.Close()
	reread, err := peer.Avatar(ctx)
	sqltest.Require(t, err)
	if reread != reset {
		t.Fatal("reset did not persist", reread)
	}
	var count int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM avatar_working_state").Scan(&count))
	if count != 0 {
		t.Fatal("working override survived reset")
	}
}
