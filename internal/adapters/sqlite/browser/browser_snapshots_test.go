package browser_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	browserstore "github.com/dearsprout/sprout/internal/adapters/sqlite/browser"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func snapshotRun(t *testing.T, store *sqlite.Store, ctx context.Context, session string) browsercontract.Run {
	t.Helper()
	run, err := store.CreateBrowserRun(ctx, browsercontract.Run{
		SessionID: session, ID: recorderr.NewID(), Status: browsercontract.Closed,
		Controller: browsercontract.None, Title: "Saved browser", ExpiresAt: time.Now().Add(time.Hour),
	})
	sqltest.Require(t, err)
	return run
}

func snapshotMetadata(name string) browsercontract.ScreenshotMetadata {
	return browsercontract.ScreenshotMetadata{
		ActionID: "action", URL: browsercontract.SnapshotPrefix + name + ".png",
		Width: 960, Height: 640, ContentType: "image/png", UpdatedAtMS: time.Now().UnixMilli(),
		SHA256: strings.Repeat("ab", 32), Bytes: 4096,
	}
}

func TestBrowserSnapshotMetadataRoundTripOverwriteAndRestart(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "snapshot.sqlite")
	store, err := sqlite.Open(ctx, path, policies.New())
	sqltest.Require(t, err)
	defer store.Close()
	sqltest.Require(t, store.Migrate(ctx))
	session, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	run := snapshotRun(t, store, ctx, session.ID)
	before, err := store.Events(ctx, session.ID, 0, 100)
	sqltest.Require(t, err)
	first := snapshotMetadata("first")
	first.Sequence = 999 // Only the database allocates sequence numbers.
	tabs := json.RawMessage(`{"id":"tab-1","title":"First tab","active":true}`)
	sqltest.Require(t, store.SaveBrowserSnapshotMetadata(ctx, session.ID, run.ID, first, tabs))
	got, gotTabs, err := store.BrowserSnapshotMetadata(ctx, session.ID, run.ID)
	sqltest.Require(t, err)
	first.Sequence = 1
	if !reflect.DeepEqual(got, first) || !bytes.Equal(gotTabs, tabs) {
		t.Fatalf("snapshot metadata mismatch: %+v, %s", got, gotTabs)
	}
	projection, err := store.BrowserRun(ctx, session.ID, run.ID)
	sqltest.Require(t, err)
	if !projection.PreviewAvailable {
		t.Fatal("stored metadata did not project a preview")
	}
	second := snapshotMetadata("second")
	index := int64(2)
	second.ActionIndex, second.BrokerInstanceID = &index, "broker"
	tabs = json.RawMessage(`{"id":"tab-2","title":"Latest tab"}`)
	sqltest.Require(t, store.SaveBrowserSnapshotMetadata(ctx, session.ID, run.ID, second, tabs))
	store.Close()
	reopened, err := sqlite.Open(ctx, path, policies.New())
	sqltest.Require(t, err)
	defer reopened.Close()
	sqltest.Require(t, reopened.Migrate(ctx))
	latest, latestTabs, err := reopened.BrowserSnapshotMetadata(ctx, session.ID, run.ID)
	sqltest.Require(t, err)
	second.Sequence = 2
	if !reflect.DeepEqual(latest, second) || !bytes.Equal(latestTabs, tabs) {
		t.Fatalf("latest metadata was not persisted: %+v, %s", latest, latestTabs)
	}
	refs, err := reopened.BrowserSnapshotReferences(ctx)
	sqltest.Require(t, err)
	if !reflect.DeepEqual(refs, []string{second.URL}) {
		t.Fatalf("overwrite references: %v", refs)
	}
	var raw string
	sqltest.Require(t, reopened.Pool.QueryRowContext(ctx, `SELECT latest_screenshot_json FROM browser_runs WHERE session_id=?1 AND browser_run_id=?2`, session.ID, run.ID).Scan(&raw))
	for _, field := range []string{"action_id", "content_type", "updated_at_ms", "action_index", "broker_instance_id", "sequence"} {
		if !strings.Contains(raw, `"`+field+`"`) {
			t.Fatalf("missing reference field %s: %s", field, raw)
		}
	}
	messages, err := reopened.Messages(ctx, session.ID, 100)
	sqltest.Require(t, err)
	after, err := reopened.Events(ctx, session.ID, 0, 100)
	sqltest.Require(t, err)
	if len(messages) != 0 || len(after) != len(before) {
		t.Fatal("metadata wrote message content or replay events")
	}
}

func TestBrowserSnapshotMetadataOwnershipArchiveAndDelete(t *testing.T) {
	store, ctx := sqltest.Database(t)
	session, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	other, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	run := snapshotRun(t, store, ctx, session.ID)
	meta, tabs := snapshotMetadata("retained"), json.RawMessage(`null`)
	if _, _, err := store.BrowserSnapshotMetadata(ctx, session.ID, run.ID); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("missing snapshot: %v", err)
	}
	sqltest.Require(t, store.SaveBrowserSnapshotMetadata(ctx, session.ID, run.ID, meta, tabs))
	for _, identity := range [][2]string{{other.ID, run.ID}, {session.ID, recorderr.NewID()}, {recorderr.NewID(), run.ID}} {
		if err := store.SaveBrowserSnapshotMetadata(ctx, identity[0], identity[1], meta, tabs); !errors.Is(err, recorderr.ErrNotFound) {
			t.Fatalf("foreign write: %v", err)
		}
		if _, _, err := store.BrowserSnapshotMetadata(ctx, identity[0], identity[1]); !errors.Is(err, recorderr.ErrNotFound) {
			t.Fatalf("foreign read: %v", err)
		}
	}
	archived := true
	_, err = store.ChangeSession(ctx, session.ID, chatdata.SessionChange{Archived: &archived})
	sqltest.Require(t, err)
	if err := store.SaveBrowserSnapshotMetadata(ctx, session.ID, run.ID, meta, tabs); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("archived write: %v", err)
	}
	if _, _, err := store.BrowserSnapshotMetadata(ctx, session.ID, run.ID); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("archived read: %v", err)
	}
	refs, err := store.BrowserSnapshotReferences(ctx)
	sqltest.Require(t, err)
	if !reflect.DeepEqual(refs, []string{meta.URL}) {
		t.Fatalf("GC lost archived reference: %v", refs)
	}
	sqltest.Require(t, store.DeleteSession(ctx, session.ID))
	refs, err = store.BrowserSnapshotReferences(ctx)
	sqltest.Require(t, err)
	if !reflect.DeepEqual(refs, []string{meta.URL}) {
		t.Fatalf("GC lost deleted session snapshot: %v", refs)
	}
	if _, _, err := store.BrowserSnapshotMetadata(ctx, session.ID, run.ID); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("deleted metadata visible: %v", err)
	}
	meta.URL = "browser/other.png"
	run = snapshotRun(t, store, ctx, other.ID)
	sqltest.Require(t, store.SaveBrowserSnapshotMetadata(ctx, other.ID, run.ID, meta, tabs))
	_, err = store.Pool.ExecContext(ctx, `DELETE FROM browser_runs WHERE session_id=?1 AND browser_run_id=?2`, other.ID, run.ID)
	sqltest.Require(t, err)
	refs, err = store.BrowserSnapshotReferences(ctx)
	sqltest.Require(t, err)
	if !reflect.DeepEqual(refs, []string{"browser/retained.png"}) {
		t.Fatalf("run deletion changed unrelated references: %v", refs)
	}
}

func TestBrowserSnapshotMetadataConcurrentSequence(t *testing.T) {
	store, ctx := sqltest.Database(t)
	session, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	run := snapshotRun(t, store, ctx, session.ID)
	const writers = 12
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- store.SaveBrowserSnapshotMetadata(ctx, session.ID, run.ID, snapshotMetadata("concurrent"), json.RawMessage(`null`))
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		sqltest.Require(t, err)
	}
	meta, _, err := store.BrowserSnapshotMetadata(ctx, session.ID, run.ID)
	sqltest.Require(t, err)
	if meta.Sequence != writers {
		t.Fatalf("lost sequence increments: %d", meta.Sequence)
	}
}

func TestBrowserSnapshotMetadataRejectsInvalidInput(t *testing.T) {
	store, ctx := sqltest.Database(t)
	session, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	run := snapshotRun(t, store, ctx, session.ID)
	for _, tc := range []struct {
		name   string
		change func(*browsercontract.ScreenshotMetadata)
	}{
		{"physical path", func(m *browsercontract.ScreenshotMetadata) { m.URL = "/tmp/image.png" }},
		{"remote URL", func(m *browsercontract.ScreenshotMetadata) { m.URL = "https://example.com/image.png" }},
		{"other sandbox directory", func(m *browsercontract.ScreenshotMetadata) { m.URL = "sandbox://workspace/files/image.png" }},
		{"traversal", func(m *browsercontract.ScreenshotMetadata) {
			m.URL = browsercontract.SnapshotPrefix + "../image.png"
		}},
		{"encoded traversal", func(m *browsercontract.ScreenshotMetadata) {
			m.URL = browsercontract.SnapshotPrefix + "%2e%2e/image.png"
		}},
		{"empty file", func(m *browsercontract.ScreenshotMetadata) { m.URL = browsercontract.SnapshotPrefix }},
		{"query", func(m *browsercontract.ScreenshotMetadata) { m.URL += "?physical=/tmp" }},
		{"non-PNG", func(m *browsercontract.ScreenshotMetadata) { m.ContentType = "image/jpeg" }},
		{"empty bytes", func(m *browsercontract.ScreenshotMetadata) { m.Bytes = 0 }},
		{"large bytes", func(m *browsercontract.ScreenshotMetadata) { m.Bytes = browserstore.MaxBrowserSnapshotBytes + 1 }},
		{"empty width", func(m *browsercontract.ScreenshotMetadata) { m.Width = 0 }},
		{"large dimension", func(m *browsercontract.ScreenshotMetadata) { m.Width = browserstore.MaxBrowserSnapshotDimension + 1 }},
		{"large pixels", func(m *browsercontract.ScreenshotMetadata) { m.Width, m.Height = 8192, 8192 }},
		{"short digest", func(m *browsercontract.ScreenshotMetadata) { m.SHA256 = "ab" }},
		{"invalid digest", func(m *browsercontract.ScreenshotMetadata) { m.SHA256 = strings.Repeat("zz", 32) }},
		{"timestamp", func(m *browsercontract.ScreenshotMetadata) { m.UpdatedAtMS = 0 }},
		{"action index", func(m *browsercontract.ScreenshotMetadata) { value := int64(-1); m.ActionIndex = &value }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			meta := snapshotMetadata("invalid")
			tc.change(&meta)
			if err := store.SaveBrowserSnapshotMetadata(ctx, session.ID, run.ID, meta, json.RawMessage(`null`)); !errors.Is(err, recorderr.ErrInvalid) {
				t.Fatalf("invalid metadata accepted: %v", err)
			}
		})
	}
	for _, tabs := range []json.RawMessage{nil, json.RawMessage(`[{`), json.RawMessage(`[]`), json.RawMessage(`"tab"`)} {
		if err := store.SaveBrowserSnapshotMetadata(ctx, session.ID, run.ID, snapshotMetadata("invalid"), tabs); !errors.Is(err, recorderr.ErrInvalid) {
			t.Fatalf("invalid tabs accepted: %v", err)
		}
	}
	for _, identity := range [][2]string{{"", run.ID}, {session.ID, " "}} {
		if err := store.SaveBrowserSnapshotMetadata(ctx, identity[0], identity[1], snapshotMetadata("invalid"), json.RawMessage(`null`)); !errors.Is(err, recorderr.ErrInvalid) {
			t.Fatalf("invalid identity write: %v", err)
		}
		if _, _, err := store.BrowserSnapshotMetadata(ctx, identity[0], identity[1]); !errors.Is(err, recorderr.ErrInvalid) {
			t.Fatalf("invalid identity read: %v", err)
		}
	}
	if _, _, err := store.BrowserSnapshotMetadata(ctx, session.ID, run.ID); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("invalid input created metadata: %v", err)
	}
}
