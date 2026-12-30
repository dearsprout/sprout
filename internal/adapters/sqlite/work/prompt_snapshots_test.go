package work_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func TestPromptSnapshotsPersistAndIsolateWork(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "prompt recovery"})
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "test"})
	sqltest.Require(t, err)
	work, err := s.Claim(ctx, "prompt-owner", time.Minute)
	sqltest.Require(t, err)
	raw, err := json.Marshal(prompt.Defaults())
	sqltest.Require(t, err)
	first, err := s.PinWorkPrompts(ctx, work, raw)
	sqltest.Require(t, err)
	dir := filepath.Join(t.TempDir(), "override")
	sqltest.Require(t, prompt.Export(dir, "session/title"))
	sqltest.Require(t, os.WriteFile(filepath.Join(dir, "session/title.md"), []byte("new title behavior"), 0600))
	next, err := prompt.Apply(dir)
	sqltest.Require(t, err)
	changed, err := json.Marshal(next)
	sqltest.Require(t, err)
	again, err := s.PinWorkPrompts(ctx, work, changed)
	sqltest.Require(t, err)
	if string(again) != string(first) {
		t.Fatal("retry replaced work revision")
	}
	other, err := s.WorkPrompts(ctx, "other-session", work.ID)
	sqltest.Require(t, err)
	if len(other) != 0 {
		t.Fatal("cross-session read")
	}
	forged := work
	forged.SessionID = "other-session"
	if _, err = s.PinWorkPrompts(ctx, forged, changed); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("forged session: %v", err)
	}
	forged = work
	forged.Generation++
	if _, err = s.PinWorkPrompts(ctx, forged, changed); !errors.Is(err, job.ErrLease) {
		t.Fatalf("stale lease: %v", err)
	}
	path := os.Getenv("SPROUT_TEST_DATABASE_PATH")
	s.Close()
	reopened, err := sqlite.Open(ctx, path, policies.New())
	sqltest.Require(t, err)
	defer reopened.Close()
	sqltest.Require(t, reopened.Migrate(ctx))
	saved, err := reopened.WorkPrompts(ctx, session.ID, work.ID)
	sqltest.Require(t, err)
	if string(saved) != string(first) {
		t.Fatal("restart lost snapshot")
	}
	sqltest.Require(t, os.RemoveAll(dir))
	snap, err := prompt.Decode(saved)
	sqltest.Require(t, err)
	if promptdata.Resolve(prompt.WithSnapshot(ctx, snap), "session/title") != promptdata.Block("session/title") {
		t.Fatal("saved semantics changed")
	}
	independent, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "independent.sqlite"), policies.New())
	sqltest.Require(t, err)
	defer independent.Close()
	sqltest.Require(t, independent.Migrate(ctx))
	missing, err := independent.WorkPrompts(ctx, session.ID, work.ID)
	sqltest.Require(t, err)
	if len(missing) != 0 {
		t.Fatal("instance leak")
	}
}
