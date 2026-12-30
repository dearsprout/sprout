package common_test

import (
	"errors"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
)

func TestChangesOnlyAfterCommit(t *testing.T) {
	s, ctx := sqltest.Database(t)
	ch := s.Changes.Events.Watch()
	checkQuiet := func() {
		t.Helper()
		select {
		case <-ch:
			t.Fatal("premature wake")
		default:
		}
	}
	change := func(tx *common.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE user_settings SET revision=revision+1")
		checkQuiet()
		return err
	}
	stop := errors.New("stop")
	if err := s.Write(ctx, func(tx *common.Tx) error {
		if err := change(tx); err != nil {
			return err
		}
		return stop
	}); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	checkQuiet()
	// The callback succeeds, but a deferred foreign key rejects COMMIT.
	err := s.Write(ctx, func(tx *common.Tx) error {
		if err := change(tx); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `PRAGMA defer_foreign_keys=ON;
			INSERT INTO session_events(session_id,event_seq) VALUES('missing',1)`)
		sqltest.Require(t, err)
		return nil
	})
	if err == nil {
		t.Fatal("expected a failed commit")
	}
	checkQuiet()
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE user_settings SET revision=revision+1 WHERE false")
		return err
	}))
	checkQuiet()
	sqltest.Require(t, s.Write(ctx, change))
	select {
	case <-ch:
	default:
		t.Fatal("commit not observed")
	}
	ch = s.Changes.Events.Watch()
	checkQuiet()
}

func TestExternalCommitDetected(t *testing.T) {
	s, ctx := sqltest.Database(t)
	ch := s.Changes.Events.Watch()
	go s.WatchChanges(ctx)
	time.Sleep(250 * time.Millisecond)
	_, err := s.Pool.ExecContext(ctx, "UPDATE user_settings SET revision=revision+1")
	sqltest.Require(t, err)
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("external commit not observed")
	}
}

func TestUnwatchedWriteIsLocal(t *testing.T) {
	s, ctx := sqltest.Database(t)
	_, err := s.Pool.ExecContext(ctx, "CREATE TABLE unwatched(n)")
	sqltest.Require(t, err)
	ch := s.Changes.Watchers.Watch()
	go s.WatchChanges(ctx)
	for range 6 {
		time.Sleep(100 * time.Millisecond)
		sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
			_, err := tx.ExecContext(ctx, "INSERT INTO unwatched VALUES(1)")
			return err
		}))
	}
	select {
	case <-ch:
		t.Fatal("a write of this process was taken for an external one")
	case <-time.After(500 * time.Millisecond):
	}
}
