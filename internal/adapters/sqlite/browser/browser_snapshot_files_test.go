package browser_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/exec/snapshots"
	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/capabilities/browser"
	contract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func browserSnapshotFiles(t *testing.T, store *sqlite.Store) (*snapshots.FileSnapshots, string) {
	t.Helper()
	directory := t.TempDir()
	files, err := snapshots.NewFileSnapshots(store, directory)
	sqltest.Require(t, err)
	t.Cleanup(func() { _ = files.Close() })
	return files, directory
}

func TestBrowserFileSnapshotsReferencesAndLifecycle(t *testing.T) {
	store, ctx := sqltest.Database(t)
	files, workspace := browserSnapshotFiles(t, store)
	session, err := store.CreateSession(ctx, chatdata.SessionInput{})
	sqltest.Require(t, err)
	lifetime, cancel := context.WithCancel(ctx)
	manager := browser.New(lifetime, store, &sqltest.BrowserFixture{}, browser.WithSnapshots(files))
	defer func() { cancel(); manager.Wait() }()
	id := recorderr.NewID()
	_, _, err = manager.OpenManual(ctx, session.ID, id)
	sqltest.Require(t, err)
	var body bytes.Buffer
	sqltest.Require(t, png.Encode(&body, image.NewGray(image.Rect(0, 0, 3, 3))))
	sqltest.Require(t, files.SaveBrowserSnapshot(ctx, session.ID, id, body.Bytes(), []byte(`[{"id":"tab","url":"https://example.com","title":"Final","active":true}]`)))
	meta, tab, err := store.BrowserSnapshotMetadata(ctx, session.ID, id)
	sqltest.Require(t, err)
	if meta.Sequence != 1 || meta.Bytes != int64(body.Len()) || !strings.Contains(string(tab), `"active":true`) {
		t.Fatalf("metadata %+v %s", meta, tab)
	}
	physical := filepath.Join(workspace, meta.URL)
	actual, err := os.ReadFile(physical)
	sqltest.Require(t, err)
	if !bytes.Equal(actual, body.Bytes()) {
		t.Fatal("file contents differ")
	}
	snap, err := files.BrowserSnapshot(ctx, session.ID, id)
	sqltest.Require(t, err)
	if !bytes.Equal(snap.PNG, body.Bytes()) {
		t.Fatal("read mismatch")
	}
	other, err := store.CreateSession(ctx, chatdata.SessionInput{})
	sqltest.Require(t, err)
	if _, err = files.BrowserSnapshot(ctx, other.ID, id); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatalf("cross-session read %v", err)
	}
	// A replaced file must never be served as the recorded screenshot.
	sqltest.Require(t, os.WriteFile(physical, bytes.Repeat([]byte{'x'}, body.Len()), 0600))
	if _, err = files.BrowserSnapshot(ctx, session.ID, id); !errors.Is(err, contract.ErrPreviewUnavailable) {
		t.Fatalf("tampered image %v", err)
	}
	sqltest.Require(t, files.SaveBrowserSnapshot(ctx, session.ID, id, body.Bytes(), []byte(`[]`)))
	sqltest.Require(t, files.Collect(ctx))
	if _, err = os.Stat(physical); err != nil {
		t.Fatal("GC removed referenced image", err)
	}
	_, err = store.Pool.ExecContext(ctx, "DELETE FROM browser_runs WHERE session_id=?1 AND browser_run_id=?2", session.ID, id)
	sqltest.Require(t, err)
	sqltest.Require(t, files.Collect(ctx))
	if _, err = os.Stat(physical); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unreferenced screenshot retained", err)
	}
}
