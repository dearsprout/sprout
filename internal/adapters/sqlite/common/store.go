package common

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"embed"
	"encoding/json"
	"errors"
	"fmt"

	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"

	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

//go:embed schema.sql objects.sql visibility.sql seed.sql
var Schema embed.FS

const SchemaVersion = 59

// CurrentSchemaVersion is the schema accepted and initialized by this build.
func CurrentSchemaVersion() int { return SchemaVersion }

// Scanner is the common read surface of sql.Row and sql.Rows.
type Scanner interface{ Scan(...any) error }

type DB struct {
	Changes        Changes
	path           string
	Files          ArtifactFiles
	Restarting     atomic.Bool
	LiveProgress   sync.Map // ProgressKey -> *progress.Tracker, held only for an active lease.
	SessionStopped func(string)
	VoiceActive    func(session, call string) bool

	Rules          *Policies
	Admission      func() json.RawMessage
	WebsiteMatcher permissions.WebsiteMatcher
	Pool           *sql.DB

	ContextMu           sync.RWMutex
	appChanged          func(string, bool)
	watcherStop         func(string, string)
	contextSource       func() (proactivitydata.UserContext, error)
	researchDefinitions func(bool) []connectorcontract.ResearchDefinition
	ResearchPlans       []string

	ScheduledReadPlan   func(context.Context, workdata.Work, int, tool.Call) (permissions.Action, bool, error)
	CapabilityValidator func(context.Context, []skills.ResearchUse, map[string]skills.Policy) error
}

// Open accepts a local filename, not a server connection string. SQLite owns
// cross-process locking; each connection receives the same durability settings.
func Open(ctx context.Context, path string, rules *Policies) (*DB, error) {
	if strings.TrimSpace(path) == "" || path == ":memory:" || strings.Contains(path, "\x00") || strings.Contains(path, "://") || strings.HasPrefix(path, "file:") {
		return nil, errors.New("SQLite database requires a local file path")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve SQLite database path: %w", err)
	}
	if err = os.MkdirAll(filepath.Dir(abs), 0700); err != nil {
		return nil, fmt.Errorf("create SQLite data directory: %w", err)
	}
	// Create private files even when the caller's umask permits group/world reads.
	f, err := os.OpenFile(abs, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("open SQLite database file: %w", err)
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: abs}
	q := u.Query()
	q.Set("_txlock", "immediate")
	q.Set("_time_format", "sqlite")
	for _, p := range []string{"foreign_keys(1)", "busy_timeout(5000)", "journal_mode(WAL)", "synchronous(FULL)"} {
		q.Add("_pragma", p)
	}
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, fmt.Errorf("open SQLite: %w", err)
	}
	// Readers do not block the writer in WAL mode. BEGIN IMMEDIATE takes the
	// writer reservation before any read, preventing deferred-upgrade races.
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(8)
	s := &DB{Pool: db, Rules: rules, path: abs}
	if err = s.Ping(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *DB) Close() { _ = s.Pool.Close() }

func (s *DB) Ping(ctx context.Context) error {
	if err := s.Pool.PingContext(ctx); err != nil {
		return fmt.Errorf("connect to SQLite: %w", err)
	}
	return nil
}

// SetWatcherStop registers cancellation for committed watcher changes.
func (s *DB) SetWatcherStop(handler func(session, id string)) {
	s.ContextMu.Lock()
	defer s.ContextMu.Unlock()
	s.watcherStop = handler
}

// SetAppChangeHandler registers a non-blocking post-commit queue.
func (s *DB) SetAppChangeHandler(handler func(id string, stateChange bool)) {
	s.ContextMu.Lock()
	defer s.ContextMu.Unlock()
	s.appChanged = handler
}

// write runs one short atomic write. The database's reserved writer lock spans
// sequence allocation through commit, so a reconnect cursor cannot skip an
// event committed later with a smaller sequence. Model/network calls must stay
// outside this transaction.
func (s *DB) Write(ctx context.Context, fn func(*Tx) error) error {
	return s.Transaction(ctx, nil, fn)
}

func (s *DB) Transaction(ctx context.Context, options *sql.TxOptions, fn func(*Tx) error) error {
	connection, err := s.Pool.Conn(ctx)
	if err != nil {
		return err
	}
	defer connection.Close()
	return s.transactionOn(ctx, connection, options, fn)
}

func (s *DB) transactionOn(ctx context.Context, connection *sql.Conn, options *sql.TxOptions, fn func(*Tx) error) error {
	notify, release, err := s.Changes.collect(connection)
	if err != nil {
		return err
	}
	defer release()
	tx, err := connection.BeginTx(ctx, options)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	bound := s.bind(tx)
	if err = fn(bound); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		// SQLite leaves a failed deferred-constraint COMMIT active. database/sql
		// marks the Tx done even on that error, so Tx.Rollback cannot clean it up.
		// Retain the exact connection until the native rollback has completed.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, rollbackErr := connection.ExecContext(cleanup, "ROLLBACK"); rollbackErr != nil {
			// Never return a connection with uncertain transaction state to the pool.
			_ = connection.Raw(func(any) error { return driver.ErrBadConn })
		}
		return err
	}
	notify()
	if len(bound.watcherStops) > 0 {
		s.ContextMu.RLock()
		stop := s.watcherStop
		s.ContextMu.RUnlock()
		if stop != nil {
			for _, v := range bound.watcherStops {
				stop(v[0], v[1])
			}
		}
	}
	if len(bound.removed) > 0 {
		s.releaseFiles(context.WithoutCancel(ctx), connection, bound.removed)
	}
	if len(bound.appChanges) > 0 {
		s.ContextMu.RLock()
		changed := s.appChanged
		s.ContextMu.RUnlock()
		if changed != nil {
			for id, stateChange := range bound.appChanges {
				changed(id, stateChange)
			}
		}
	}
	return nil
}
