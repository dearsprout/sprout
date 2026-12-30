package files

import (
	"errors"
	"fmt"
	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestAcceptanceCursorlessExpiredReplay(t *testing.T) {
	s, _, _ := testService(t)
	sub, err := s.Subscribe(workspacefs.SubscribeRequest{Add: []string{"workspace/user"}})
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	for range eventRetention + 2 {
		s.emitLocked("workspace/user/x", "modified", false)
	}
	s.mu.Unlock()
	events, _, err := s.Events(sub.ConnID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || !events[0].RefreshRequired {
		t.Fatalf("cursorless replay silently lost events: got %d records, first seq=%d refresh=%v; want explicit refresh", len(events), events[0].Seq, events[0].RefreshRequired)
	}
}

func TestAcceptanceUploadDeleteRecreateRetainsTombstone(t *testing.T) {
	root, private := t.TempDir(), t.TempDir()
	s, err := Open(root, private, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := "workspace/user/file.txt"
	if _, _, err = s.Upload("workspace", "old", p, []byte("payload")); err != nil {
		t.Fatal(err)
	}
	if err = s.Delete(p, false); err != nil {
		t.Fatal(err)
	}
	put(t, s, p, "payload")
	s.Close()
	s, err = Open(root, private, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	record, _, err := s.Upload("workspace", "old", "workspace/user/file.txt", []byte("payload"))
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != "deleted" {
		t.Fatalf("deleted upload identity attached to replacement file: status=%s", record.Status)
	}
}

func TestAcceptancePendingUploadDeleteDoesNotResurrect(t *testing.T) {
	s, root, private := testService(t)
	p := "workspace/user/pending.txt"
	data := []byte("payload")
	key, _ := uploadKey("workspace", "pending-delete")
	// Model crash after file commit but before durable completed receipt.
	record := workspacefs.UploadRecord{Pipeline: "workspace", LocalIdentifier: "pending-delete", Path: p, SHA256: digest(data), Size: len(data), Status: "pending"}
	if err := s.saveRecord(key, record); err != nil {
		t.Fatal(err)
	}
	put(t, s, p, string(data))
	if err := s.Delete(p, false); err != nil {
		t.Fatal(err)
	}
	restarted, err := Open(root, private, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	record, replay, err := restarted.Upload("workspace", "pending-delete", p, data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(root, p)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("deleted file resurrected after pending recovery: status=%s replay=%v stat=%v", record.Status, replay, err)
	}
}

func TestAcceptanceLargeRootStillOpens(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < workspacefs.MaxEntries+1; i++ {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("%05d.txt", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	s, err := Open(root, t.TempDir(), nil)
	if err != nil {
		t.Fatalf("oversized file inventory prevents instance startup: %v", err)
	}
	defer s.Close()
	if _, err = s.Read(workspacefs.ReadRequest{Path: "00000.txt"}); err != nil {
		t.Fatal(err)
	}
}

func TestAcceptanceRejectedDeletePreservesUpload(t *testing.T) {
	s, _, _ := testService(t)
	if _, _, err := s.Upload("workspace", "not-deleted", "workspace/user/group/a.txt", []byte("payload")); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("workspace/user/group", false); err == nil {
		t.Fatal("expected nonempty directory failure")
	}
	record, _, err := s.Upload("workspace", "not-deleted", "workspace/user/group/a.txt", []byte("payload"))
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != "completed" {
		t.Fatalf("failed nonrecursive delete invalidated live upload: %s", record.Status)
	}
}

func TestAcceptanceMissingRenameSourcePreservesTargetUpload(t *testing.T) {
	s, _, _ := testService(t)
	if _, _, err := s.Upload("workspace", "not-overwritten", "workspace/user/live.txt", []byte("payload")); err != nil {
		t.Fatal(err)
	}
	if err := s.Rename("workspace/user/missing.txt", "workspace/user/live.txt", false, true); err == nil {
		t.Fatal("expected missing source failure")
	}
	record, _, err := s.Upload("workspace", "not-overwritten", "workspace/user/live.txt", []byte("payload"))
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != "completed" {
		t.Fatalf("missing source rename invalidated untouched target upload: %s", record.Status)
	}
}

func TestAcceptanceRenameOntoDirectoryPreservesUpload(t *testing.T) {
	s, _, _ := testService(t)
	if _, _, err := s.Upload("workspace", "not-moved", "workspace/user/live.txt", []byte("payload")); err != nil {
		t.Fatal(err)
	}
	if err := s.root.Mkdir("workspace/user/directory", 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.Rename("workspace/user/live.txt", "workspace/user/directory", false, true); err == nil {
		t.Fatal("expected file onto directory rename failure")
	}
	record, _, err := s.Upload("workspace", "not-moved", "workspace/user/live.txt", []byte("payload"))
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != "completed" {
		t.Fatalf("invalid rename detached live source upload: %s", record.Status)
	}
}
