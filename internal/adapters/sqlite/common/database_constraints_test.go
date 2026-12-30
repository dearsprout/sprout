package common_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
)

func TestSQLiteSchemaAndConnectionSettings(t *testing.T) {
	s, ctx := sqltest.Database(t)
	var tables int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE type='table' AND name NOT LIKE 'sqlite_%'").Scan(&tables))
	if tables != 152 {
		t.Fatalf("schema tables=%d, want 152", tables)
	}
	var journal string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journal))
	if journal != "wal" {
		t.Fatalf("journal mode=%s", journal)
	}
	var foreignKeys, busy, synchronous int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&foreignKeys))
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&busy))
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&synchronous))
	if foreignKeys != 1 || busy != 5000 || synchronous != 2 {
		t.Fatalf("foreign_keys=%d busy_timeout=%d synchronous=%d", foreignKeys, busy, synchronous)
	}
	_, err := s.Pool.ExecContext(ctx, "INSERT INTO session_events(session_id,event_seq) VALUES('missing',1)")
	if err == nil {
		t.Fatal("orphan session event accepted")
	}
	var check string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&check))
	if check != "ok" {
		t.Fatal(check)
	}
	rows, err := s.Pool.QueryContext(ctx, "PRAGMA foreign_key_check")
	sqltest.Require(t, err)
	defer rows.Close()
	if rows.Next() {
		t.Fatal("initial schema contains foreign key violations")
	}
	sqltest.Require(t, rows.Err())
	info, err := os.Stat(os.Getenv("SPROUT_TEST_DATABASE_PATH"))
	sqltest.Require(t, err)
	if info.Mode().Perm()&0077 != 0 {
		t.Fatalf("database permissions=%v", info.Mode())
	}
}

func TestSQLiteTransactionsRollbackAndSequenceAcrossReopen(t *testing.T) {
	s, ctx := sqltest.Database(t)
	insert := func(tx *common.Tx) (int64, error) {
		var seq int64
		err := tx.QueryRowContext(ctx, "INSERT INTO chat_events(kind,event_name,transcript_surface,visibility,source,payload_json) VALUES('work','probe','background','internal','test','{}') RETURNING event_seq").Scan(&seq)
		return seq, err
	}
	abort := errors.New("abort")
	err := s.Write(ctx, func(tx *common.Tx) error {
		if _, err := insert(tx); err != nil {
			return err
		}
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatal(err)
	}
	var count int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM chat_events").Scan(&count))
	if count != 0 {
		t.Fatal("rolled back event survived")
	}
	const writers = 24
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- s.Write(ctx, func(tx *common.Tx) error { _, err := insert(tx); return err })
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		sqltest.Require(t, err)
	}
	var maximum, distinct int64
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(DISTINCT event_seq),max(event_seq) FROM chat_events").Scan(&distinct, &maximum))
	if distinct != writers {
		t.Fatalf("events=%d", distinct)
	}
	s.Close()
	peer, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer peer.Close()
	sqltest.Require(t, peer.Migrate(ctx))
	var next int64
	sqltest.Require(t, peer.Write(ctx, func(tx *common.Tx) error { var err error; next, err = insert(tx); return err }))
	if next <= maximum {
		t.Fatalf("sequence regressed after reopen: %d <= %d", next, maximum)
	}
}

func TestSQLiteIndependentInstancesAndWriterReservation(t *testing.T) {
	s, ctx := sqltest.Database(t)
	peer, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer peer.Close()
	tx, err := s.BeginTx(ctx, nil)
	sqltest.Require(t, err)
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		close(started)
		done <- peer.Write(ctx, func(tx *common.Tx) error {
			_, err := tx.ExecContext(ctx, "UPDATE user_settings SET revision=revision+1")
			return err
		})
	}()
	<-started
	select {
	case err := <-done:
		t.Fatalf("second writer entered reserved transaction: %v", err)
	case <-time.After(25 * time.Millisecond):
	}
	// WAL readers remain available while the writer owns a reservation.
	var revision int64
	sqltest.Require(t, peer.Pool.QueryRowContext(ctx, "SELECT revision FROM user_settings").Scan(&revision))
	sqltest.Require(t, tx.Commit())
	sqltest.Require(t, <-done)
	other, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "other.sqlite"), policies.New())
	sqltest.Require(t, err)
	defer other.Close()
	sqltest.Require(t, other.Migrate(ctx))
	sqltest.Require(t, other.Pool.QueryRowContext(ctx, "SELECT revision FROM user_settings").Scan(&revision))
	if revision != 0 {
		t.Fatalf("instances share state: revision=%d", revision)
	}
}

func TestSQLiteRejectsUnknownAndUnversionedDatabases(t *testing.T) {
	ctx := context.Background()
	for _, version := range []int{0, 1, 56, common.SchemaVersion + 1} {
		path := filepath.Join(t.TempDir(), "unknown.sqlite")
		s, err := sqlite.Open(ctx, path, policies.New())
		sqltest.Require(t, err)
		_, err = s.Pool.ExecContext(ctx, "CREATE TABLE keep_user_data(value TEXT); INSERT INTO keep_user_data VALUES('preserve')")
		sqltest.Require(t, err)
		if version != 0 {
			_, err = s.Pool.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version=%d", version))
			sqltest.Require(t, err)
		}
		want := "版本过旧，无法直接升级"
		if version > common.SchemaVersion {
			want = "高于程序支持的版本"
		}
		for _, err := range []error{s.Migrate(ctx), common.CheckFile(ctx, path)} {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("version %d: %v", version, err)
			}
		}
		if got, err := common.FileVersion(ctx, path); err != nil || got != version {
			t.Fatalf("version changed to %d: %v", got, err)
		}
		var value string
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT value FROM keep_user_data").Scan(&value))
		if value != "preserve" {
			t.Fatal("user data changed")
		}
		s.Close()
	}
}

func TestWorkMetadataRequiresValidJSON(t *testing.T) {
	s, ctx := sqltest.Database(t)
	_, err := s.Pool.ExecContext(ctx, "INSERT INTO agents(agent_id,status) VALUES('probe','ready')")
	sqltest.Require(t, err)
	const insert = "INSERT INTO work_items(work_id,kind,status,agent_id,acceptance_seq,metadata_json) VALUES('probe','chat','queued','probe',1,?)"
	for _, value := range []any{nil, "", "{"} {
		if _, err := s.Pool.ExecContext(ctx, insert, value); err == nil {
			t.Fatalf("accepted invalid work metadata: %v", value)
		}
	}
	_, err = s.Pool.ExecContext(ctx, insert, "{}")
	sqltest.Require(t, err)
}

func TestSQLiteTimestampRoundTrip(t *testing.T) {
	s, ctx := sqltest.Database(t)
	_, err := s.Pool.ExecContext(ctx, "CREATE TABLE timestamp_probe(value DATETIME NOT NULL)")
	sqltest.Require(t, err)
	want := time.Date(2026, 12, 4, 10, 11, 12, 123456789, time.UTC)
	_, err = s.Pool.ExecContext(ctx, "INSERT INTO timestamp_probe VALUES(?)", want)
	sqltest.Require(t, err)
	var got time.Time
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT value FROM timestamp_probe").Scan(&got))
	if !got.Equal(want) {
		t.Fatalf("timestamp=%s want %s", got, want)
	}
	var expression common.Time
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT max(value) FROM timestamp_probe").Scan(&expression))
	if !expression.Valid || !expression.Equal(want) {
		t.Fatalf("expression timestamp=%v", expression)
	}
}

func TestSQLiteNativeLifecycleTriggers(t *testing.T) {
	s, ctx := sqltest.Database(t)
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := s.Pool.ExecContext(ctx, query, args...)
		sqltest.Require(t, err)
	}
	exec("INSERT INTO sessions(session_id) VALUES('lifecycle')")
	exec("INSERT INTO session_settings(session_id,title) VALUES('lifecycle','test')")
	var epoch int
	readEpoch := func() int {
		t.Helper()
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT research_generation FROM session_settings WHERE session_id='lifecycle'").Scan(&epoch))
		return epoch
	}
	if readEpoch() != 1 {
		t.Fatal("incorrect initial epoch")
	}
	exec("UPDATE session_settings SET settings_json=json_set(settings_json,'$.followups',json('false')) WHERE session_id='lifecycle'")
	exec("UPDATE session_settings SET settings_json=json_set(settings_json,'$.followups',json('true')) WHERE session_id='lifecycle'")
	if readEpoch() != 3 {
		t.Fatal("followup ABA did not invalidate old evidence")
	}
	exec("UPDATE sessions SET archived_at=updated_at WHERE session_id='lifecycle'")
	exec("UPDATE sessions SET archived_at=NULL WHERE session_id='lifecycle'")
	if readEpoch() != 5 {
		t.Fatal("archive ABA did not invalidate old evidence")
	}
	exec("UPDATE session_settings SET pinned_at='2026-12-04 00:00:00.000000000+00:00' WHERE session_id='lifecycle'")
	exec("UPDATE session_settings SET position=3 WHERE session_id='lifecycle'")
	exec("UPDATE session_settings SET pinned_at=NULL WHERE session_id='lifecycle'")
	var order *int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT position FROM session_settings WHERE session_id='lifecycle'").Scan(&order))
	if order != nil {
		t.Fatal("unpin retained custom order")
	}
	if _, err := s.Pool.ExecContext(ctx, "UPDATE session_settings SET position=2 WHERE session_id='lifecycle'"); err == nil {
		t.Fatal("unpinned order accepted")
	}
	exec("INSERT INTO sessions(session_id,deleted_at) VALUES('retired',utc_now())")
	if _, err := s.Pool.ExecContext(ctx, "INSERT INTO sessions(session_id) VALUES('retired')"); err == nil {
		t.Fatal("retired session resurrected")
	}
	exec("INSERT INTO goals(session_id,goal_id,body,status,deleted_at) VALUES('lifecycle','deleted','','archived',utc_now())")
	exec("INSERT INTO goals(session_id,goal_id,body,status) VALUES('lifecycle','deleted','old copy','active')")
	var count int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM active_goals WHERE goal_id='deleted'").Scan(&count))
	if count != 0 {
		t.Fatal("deleted goal resurrected")
	}
}

func TestSQLiteEvidenceJSONEquality(t *testing.T) {
	s, ctx := sqltest.Database(t)
	for _, test := range []struct {
		a, b  any
		equal bool
	}{
		{`{"a":1,"b":[null,true]}`, `{ "b": [null,true], "a":1.0 }`, true},
		{`{"n":0.123456789012345678901}`, `{"n":0.123456789012345678902}`, false},
		{`true`, `1`, false}, {`null`, nil, false}, {nil, nil, true},
	} {
		var equal bool
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT json_equal(?1,?2)", test.a, test.b).Scan(&equal))
		if equal != test.equal {
			t.Fatalf("JSON equality: %v %v = %v", test.a, test.b, equal)
		}
	}
}

func TestSQLiteFailedDeferredCommitDoesNotLeakConnectionState(t *testing.T) {
	for _, method := range []string{"store", "helper"} {
		t.Run(method, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			write := s.Write
			if method == "helper" {
				write = func(ctx context.Context, fn func(*common.Tx) error) error { return s.Write(ctx, fn) }
			}
			_, err := s.Pool.ExecContext(ctx, `CREATE TABLE commit_parent(id INTEGER PRIMARY KEY);
CREATE TABLE commit_child(id INTEGER REFERENCES commit_parent(id) DEFERRABLE INITIALLY DEFERRED)`)
			sqltest.Require(t, err)
			err = write(ctx, func(tx *common.Tx) error {
				_, err := tx.ExecContext(ctx, "INSERT INTO commit_child VALUES(1)")
				return err
			})
			if err == nil {
				t.Fatal("deferred foreign key accepted at commit")
			}
			var count int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM commit_child").Scan(&count))
			if count != 0 {
				t.Fatal("failed commit left uncommitted data on a pooled connection")
			}
			sqltest.Require(t, write(ctx, func(tx *common.Tx) error {
				_, err := tx.ExecContext(ctx, "INSERT INTO commit_parent VALUES(1)")
				return err
			}))
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM commit_child").Scan(&count))
			if count != 0 {
				t.Fatal("later write committed the failed transaction's data")
			}

		})
	}
}

func TestSQLiteNonSerialPrimaryKeysPreserveDefaultsAndNullRejection(t *testing.T) {
	s, ctx := sqltest.Database(t)
	for _, model := range []string{"first", "second"} {
		_, err := s.Pool.ExecContext(ctx, `INSERT INTO user_settings(singleton,time_zone) VALUES(1,?1)
ON CONFLICT(singleton) DO UPDATE SET time_zone=excluded.time_zone,revision=revision+1`, model)
		sqltest.Require(t, err)
	}
	var count, revision int
	var model string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*),max(revision),max(time_zone) FROM user_settings").Scan(&count, &revision, &model))
	if count != 1 || revision != 2 || model != "second" {
		t.Fatalf("singleton upsert: count=%d revision=%d model=%s", count, revision, model)
	}
	// The first message has event_seq=1. An INTEGER PRIMARY KEY would silently
	// choose that valid key for the omitted reference, bypassing the caller.
	_, err := s.Pool.ExecContext(ctx, `INSERT INTO sessions(session_id) VALUES('root');
 INSERT INTO chat_events(event_seq,kind,event_name,transcript_surface,visibility,source,payload_json)
 VALUES(1,'message','probe','main_chat','visible','test','{}');
 INSERT INTO messages(message_id,event_seq,role) VALUES('message',1,'user');
 INSERT INTO session_events(session_id,event_seq) VALUES('root',1)`)
	sqltest.Require(t, err)
	if _, err := s.Pool.ExecContext(ctx, `INSERT INTO message_parts(session_id,cards_json) VALUES('root','[{}]')`); err == nil {
		t.Fatal("non-serial primary key was silently auto-allocated")
	}
	_, err = s.Pool.ExecContext(ctx, `INSERT INTO message_parts(session_id,event_seq,cards_json) VALUES('root',1,'[{}]')`)
	sqltest.Require(t, err)
}

func TestReadErrorAfterCancellation(t *testing.T) {
	s, ctx := sqltest.Database(t)
	read, cancel := context.WithCancel(ctx)
	tx, err := s.BeginTx(read, &sql.TxOptions{ReadOnly: true})
	sqltest.Require(t, err)
	cancel()
	_ = tx.Rollback()
	err = tx.Commit()
	if !errors.Is(err, sql.ErrTxDone) || !errors.Is(common.ReadError(read, "read.commit", err), context.Canceled) || !errors.Is(common.ReadError(ctx, "read.commit", err), sql.ErrTxDone) {
		t.Fatal(err)
	}
	_, err = s.Pool.Exec("INSERT INTO session_events(session_id,event_seq) VALUES('private',1)")
	if err == nil || errors.Is(common.ReadError(read, "read.query", err), context.Canceled) {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	slog.New(slog.NewTextHandler(&buf, nil)).Error("request failed", telemetry.FailureAt("http.request", common.ReadError(ctx, "read.query", err)))
	got := buf.String()
	for _, want := range []string{"step=http.request", "operation=read.query", "sqlite_primary=19", "sqlite_extended=787"} {
		if !strings.Contains(got, want) || strings.Contains(got, "private") || strings.Contains(got, "constraint failed") {
			t.Fatal(got)
		}
	}
}
