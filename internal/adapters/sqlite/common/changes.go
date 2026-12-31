package common

import (
	"context"
	"database/sql"
	"os"
	"sync/atomic"
	"time"

	"github.com/dearsprout/sprout/internal/shared/record"
	"modernc.org/sqlite"
)

// Changes contains only invalidation hints. Every reader still checks the
// committed database, including eligibility and fencing conditions.
type Changes struct {
	Events, Inputs, Queue, Schedule, Watchers, Feed, Waits, Push record.Signal
	local                                                        atomic.Uint64
}

func (c *Changes) notifyAll() {
	for _, s := range []*record.Signal{&c.Events, &c.Inputs, &c.Queue, &c.Schedule, &c.Watchers, &c.Feed, &c.Waits, &c.Push} {
		s.Notify()
	}
}

// Record affected tables, including writes made by triggers and RETURNING.
// The hook belongs to this reserved connection for this transaction only.
// Neither the hook nor a failed commit can wake a reader.
func (c *Changes) collect(conn *sql.Conn) (func(), func(), error) {
	pending := make(map[*record.Signal]bool)
	wrote := false
	hook := func(row sqlite.SQLitePreUpdateData) {
		wrote = true
		switch row.TableName {
		case "chat_events", "session_events", "session_inventory_events", "activity_events", "feed_events", "avatar_state", "assistant_settings", "user_settings":
			pending[&c.Events] = true
		case "work_inputs":
			pending[&c.Inputs] = true
		case "work_items":
			pending[&c.Inputs] = true
			// Admission, prompt binding and lifecycle changes share one row.
			pending[&c.Feed] = true
			fallthrough
		case "work_executions", "approvals", "browser_runs", "feed_continuation_batches", "proactivity_delivery_turns", "model_pauses":
			pending[&c.Queue], pending[&c.Events] = true, true
		case "job_runs":
			pending[&c.Schedule], pending[&c.Queue] = true, true
		case "jobs", "job_inputs", "deliveries", "app_schedules", "app_schedule_runs", "app_publications", "apps":
			pending[&c.Schedule] = true
		case "sessions", "session_settings":
			pending[&c.Events], pending[&c.Schedule], pending[&c.Watchers], pending[&c.Queue] = true, true, true, true
		case "watchers", "permission_policy":
			pending[&c.Watchers] = true
		case "connector_waits":
			pending[&c.Waits] = true
		case "ios_notifications", "web_push_deliveries":
			pending[&c.Push] = true
		}
		switch row.TableName {
		case "feed_schedule", "feed_settings", "feed_preferences", "feed_runs", "feed_posts", "feed_visits", "feed_post_reads", "goals", "session_signals", "user_settings":
			pending[&c.Feed] = true
		}
	}
	set := func(fn sqlite.PreUpdateHookFn) error {
		return conn.Raw(func(raw any) error { raw.(sqlite.HookRegisterer).RegisterPreUpdateHook(fn); return nil })
	}
	return func() {
		// Run logs and other unwatched tables also advance the WAL. They must
		// not look like a write by another process.
		if wrote {
			c.local.Add(1)
		}
		for s := range pending {
			s.Notify()
		}
	}, func() { _ = set(nil) }, set(hook)
}

// One metadata probe covers external writers without polling every query on
// every connection. Independent slow rescans cover missed or coincident writes.
func (s *DB) WatchChanges(ctx context.Context) {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	previous := time.Now()
	local := s.Changes.local.Load()
	modified := walTime(s.path)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := time.Now()
			current := walTime(s.path)
			seq := s.Changes.local.Load()
			if clockJump(previous, now) || current != modified && seq == local {
				s.Changes.notifyAll()
			}
			previous, modified, local = now, current, seq
		}
	}
}

func walTime(path string) int64 {
	if info, err := os.Stat(path + "-wal"); err == nil {
		return info.ModTime().UnixNano()
	}
	return 0
}
func clockJump(last, now time.Time) bool {
	wall := now.UnixNano() - last.UnixNano()
	return wall < 0 || wall > int64(time.Second) || (time.Duration(wall)-now.Sub(last)).Abs() > 100*time.Millisecond
}

func (s *DB) EventChanges() <-chan struct{} { return s.Changes.Events.Watch() }
