package files

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
	"github.com/dearsprout/sprout/internal/features/identity"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func testService(t *testing.T) (*Service, string, string) {
	t.Helper()
	root, private := t.TempDir(), t.TempDir()
	s, err := Open(root, private, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, root, private
}

func str(s string) *string { return &s }

func put(t *testing.T, s *Service, p, body string) {
	t.Helper()
	if _, err := s.Write(workspacefs.WriteRequest{Path: p, Text: str(body), CreateParent: true}); err != nil {
		t.Fatal(err)
	}
}

func TestFilesystemLifecycle(t *testing.T) {
	s, _, _ := testService(t)
	ctx := t.Context()
	put(t, s, "workspace/your_files/plan.md", "abcdef")
	r, err := s.Read(workspacefs.ReadRequest{Path: "workspace/your_files/plan.md", Offset: 2, Len: 2})
	if err != nil || r.Text == nil || *r.Text != "cd" || r.EOF {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err = s.Write(workspacefs.WriteRequest{Path: r.Path, Text: str("bad")}); !errors.Is(err, workspacefs.ErrConflict) {
		t.Fatal(err)
	}
	if _, err = s.Write(workspacefs.WriteRequest{Path: r.Path, Text: str("gh"), Append: true}); err != nil {
		t.Fatal(err)
	}
	if err = s.Rename(r.Path, "workspace/your_files/nested/done.md", true, false); err != nil {
		t.Fatal(err)
	}
	page, err := s.List(ctx, workspacefs.Query{Path: "workspace/your_files/nested", Contains: "done", Extensions: []string{".md"}})
	if err != nil || page.Total != 1 {
		t.Fatalf("%+v %v", page, err)
	}
	r, err = s.Read(workspacefs.ReadRequest{Path: page.Entries[0].Path})
	if err != nil || *r.Text != "abcdefgh" || !r.EOF {
		t.Fatalf("%+v %v", r, err)
	}
	if err = s.Delete("workspace/your_files/nested", false); err == nil {
		t.Fatal("nonempty directory deleted without recursive")
	}
	if err = s.Delete("workspace/your_files/nested", true); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Stat(r.Path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if err = s.Rename("missing", "missing", false, false); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestIsolationAndUnsafePaths(t *testing.T) {
	s, root, _ := testService(t)
	other, _, _ := testService(t)
	put(t, s, "private.txt", "one")
	if _, err := other.Read(workspacefs.ReadRequest{Path: "private.txt"}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outside, filepath.Join(root, "hard")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"../secret", "/etc/passwd", "escape/secret", "hard", "x/../../secret", "a\\b", ".sprout-hidden"} {
		t.Run(p, func(t *testing.T) {
			if _, err := s.Read(workspacefs.ReadRequest{Path: p}); err == nil {
				t.Fatal("unsafe read allowed")
			}
		})
	}
	for _, p := range []string{"../secret", "escape/new", "transcripts/x", ".", "workspace/user", "MEMORY.md"} {
		if _, err := s.Write(workspacefs.WriteRequest{Path: p, Text: str("bad"), CreateParent: true}); err == nil {
			t.Fatalf("unsafe write %s", p)
		}
	}
	got, _ := os.ReadFile(outside)
	if string(got) != "secret" {
		t.Fatal("outside data changed")
	}
	page, err := s.List(t.Context(), workspacefs.Query{})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range page.Entries {
		if strings.HasPrefix(e.Path, "escape") {
			t.Fatal("symlink enumerated")
		}
	}
}

func TestPersonaVersionAndExistingContent(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "MEMORY.md"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	docs := identity.NewDocuments(home)
	s, err := Open(home, t.TempDir(), docs)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r, err := s.Read(workspacefs.ReadRequest{Path: "~/MEMORY.md"})
	if err != nil || *r.Text != "original" {
		t.Fatalf("%+v %v", r, err)
	}
	q := workspacefs.WriteRequest{Path: "MEMORY.md", Text: str("changed"), Overwrite: true, Version: r.Version}
	if _, err = s.Write(q); err != nil {
		t.Fatal(err)
	}
	q.Text = str("stale")
	if _, err = s.Write(q); !errors.Is(err, persona.ErrPersonaDocumentChanged) {
		t.Fatal(err)
	}
	if err = s.Delete("MEMORY.md", false); !errors.Is(err, workspacefs.ErrForbidden) {
		t.Fatal(err)
	}
	if err = s.Rename("MEMORY.md", "x.md", false, false); !errors.Is(err, workspacefs.ErrForbidden) {
		t.Fatal(err)
	}
	r, err = s.Read(workspacefs.ReadRequest{Path: "MEMORY.md", Offset: 1 << 62, Len: workspacefs.MaxReadBytes})
	if err != nil || !r.EOF || r.Len != 0 {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestUploadRecoveryAndTombstone(t *testing.T) {
	root, private := t.TempDir(), t.TempDir()
	s, err := Open(root, private, nil)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("payload")
	record, replay, err := s.Upload("workspace", "key", "workspace/user/a.txt", data)
	if err != nil || replay || record.Status != "completed" {
		t.Fatalf("%+v %v %v", record, replay, err)
	}
	s.Close()
	s, err = Open(root, private, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	record, replay, err = s.Upload("workspace", "key", "workspace/user/a.txt", data)
	if err != nil || !replay {
		t.Fatalf("%+v %v %v", record, replay, err)
	}
	if _, _, err = s.Upload("workspace", "key", "workspace/user/a.txt", []byte("different")); !errors.Is(err, workspacefs.ErrConflict) {
		t.Fatal(err)
	}
	if err = s.Delete(record.Path, false); err != nil {
		t.Fatal(err)
	}
	record, replay, err = s.Upload("workspace", "key", record.Path, data)
	if err != nil || !replay || record.Status != "deleted" {
		t.Fatalf("%+v %v %v", record, replay, err)
	}
	if _, err = s.Stat(record.Path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("upload resurrected file")
	}
	// Crash after durable pending record and before final receipt.
	key, _ := uploadKey("workspace", "pending")
	p := "workspace/user/b.txt"
	pending := workspacefs.UploadRecord{Pipeline: "workspace", LocalIdentifier: "pending", Path: p, SHA256: digest(data), Size: len(data), Status: "pending"}
	if err = s.saveRecord(key, pending); err != nil {
		t.Fatal(err)
	}
	put(t, s, p, string(data))
	record, _, err = s.Upload("workspace", "pending", p, data)
	if err != nil || record.Status != "completed" {
		t.Fatalf("%+v %v", record, err)
	}
}

func TestConcurrentCreatesAndAtomicReplacement(t *testing.T) {
	s, root, _ := testService(t)
	var wg sync.WaitGroup
	success := make(chan bool, 12)
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Write(workspacefs.WriteRequest{Path: "race", Text: str("value")})
			success <- err == nil
		}()
	}
	wg.Wait()
	close(success)
	n := 0
	for ok := range success {
		if ok {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("create winners %d", n)
	}
	put(t, s, "target", "keep")
	if err := s.Rename("race", "target", false, false); !errors.Is(err, fs.ErrExist) && !errors.Is(err, workspacefs.ErrConflict) {
		t.Fatal(err)
	}
	if _, err := s.Write(workspacefs.WriteRequest{Path: "target", Text: str(strings.Repeat("x", workspacefs.MaxFileBytes+1)), Overwrite: true}); !errors.Is(err, workspacefs.ErrTooLarge) {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(root, "target"))
	if string(data) != "keep" {
		t.Fatal("failed write truncated target")
	}
	names, _ := os.ReadDir(root)
	for _, name := range names {
		if strings.HasPrefix(name.Name(), ".sprout-") {
			t.Fatal("staging leftover")
		}
	}
}

func TestEventFilteringReplayAndExternalChanges(t *testing.T) {
	s, root, _ := testService(t)
	sub, err := s.Subscribe(workspacefs.SubscribeRequest{Add: []string{"workspace/user", "../bad"}})
	if err != nil || len(sub.Rejected) != 1 {
		t.Fatalf("%+v %v", sub, err)
	}
	put(t, s, "workspace/your_files/hidden", "x")
	wake := s.EventChanges()
	put(t, s, "workspace/user/visible", "y")
	select {
	case <-wake:
	default:
		t.Fatal("no wake after write")
	}
	events, _, err := s.Events(sub.ConnID, sub.EventCursor)
	if err != nil || len(events) != 1 || events[0].Path != "workspace/user/visible" {
		t.Fatalf("%+v %v", events, err)
	}
	before := s.Cursor()
	wake = s.EventChanges()
	if err = os.WriteFile(filepath.Join(root, "workspace/user/external"), []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	err = s.scanLocked(t.Context(), true)
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-wake:
	default:
		t.Fatal("no wake on rescan")
	}
	events, _, err = s.Events(sub.ConnID, before)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range events {
		found = found || e.Path == "workspace/user/external"
	}
	if !found {
		t.Fatal(events)
	}
	events, _, err = s.Events(sub.ConnID, "another-instance:0")
	if err != nil || len(events) != 1 || !events[0].RefreshRequired {
		t.Fatalf("%+v %v", events, err)
	}
	s.mu.Lock()
	for range eventRetention + 1 {
		s.emitLocked("workspace/user/x", "modified", false)
	}
	s.mu.Unlock()
	events, _, err = s.Events(sub.ConnID, sub.EventCursor)
	if err != nil || !events[0].RefreshRequired {
		t.Fatalf("%+v %v", events, err)
	}
	sub, err = s.Subscribe(workspacefs.SubscribeRequest{ConnID: sub.ConnID, Reset: true, Add: []string{"workspace/your_files"}})
	if err != nil || len(sub.Paths) != 1 {
		t.Fatalf("%+v %v", sub, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Watch(ctx); close(done) }()
	cancel()
	<-done
}

func TestPaginationAndMedia(t *testing.T) {
	s, _, _ := testService(t)
	for i := range 5 {
		put(t, s, fmt.Sprintf("workspace/your_files/%d.txt", i), "x")
	}
	page, err := s.List(t.Context(), workspacefs.Query{Path: "workspace/your_files", Limit: 2, Offset: 2})
	if err != nil || page.Total != 5 || len(page.Entries) != 2 || !page.HasMore || page.Entries[0].Name != "2.txt" {
		t.Fatalf("%+v %v", page, err)
	}
	page, err = s.List(t.Context(), workspacefs.Query{Path: "workspace/your_files", Limit: 2, Offset: 500})
	if err != nil || len(page.Entries) != 0 || page.HasMore {
		t.Fatalf("%+v %v", page, err)
	}
}

func TestVideoThumbnail(t *testing.T) {
	f, err := os.Open("../../../shared/media/testdata/clip.mp4")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	png, err := (&Service{}).Thumbnail(t.Context(), f)
	if !(&Service{}).VideoThumbnails() && errors.Is(err, workspacefs.ErrUnavailable) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(png, []byte("\x89PNG")) {
		t.Fatal("invalid thumbnail")
	}
}
