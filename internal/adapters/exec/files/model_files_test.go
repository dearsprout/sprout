package files

import (
	"encoding/json"
	"errors"
	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
	"github.com/dearsprout/sprout/internal/features/identity"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func modelWrite(session, id, p, body, mode string) workspacefs.ModelFileRequest {
	return workspacefs.ModelFileRequest{SessionID: session, OperationID: id, Path: p, Content: body, Mode: mode}
}

func TestModelStaleReadIsNotRenewedByAppendOrEdit(t *testing.T) {
	for _, mode := range []string{"append", "edit"} {
		t.Run(mode, func(t *testing.T) {
			s, _, _ := testService(t)
			put(t, s, "note.txt", "known target")
			if _, err := s.ReadForModel(t.Context(), "s", "note.txt", 1, 10); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Write(workspacefs.WriteRequest{Path: "note.txt", Text: str("unseen addition target"), Overwrite: true}); err != nil {
				t.Fatal(err)
			}
			q := modelWrite("s", "change", "note.txt", "append", mode)
			q.OldText, q.NewText = "target", "edited"
			if _, err := s.ModifyForModel(t.Context(), q); mode == "edit" && !errors.Is(err, workspacefs.ErrReadRequired) || mode == "append" && err != nil {
				t.Fatal(err)
			}
			if _, err := s.ModifyForModel(t.Context(), modelWrite("s", "erase", "note.txt", "replacement", "overwrite")); !errors.Is(err, workspacefs.ErrReadRequired) {
				t.Fatal("mutation renewed an obsolete read", err)
			}
		})
	}
}

func TestModelReadBeforeOverwriteAndConversationIsolation(t *testing.T) {
	s, root, _ := testService(t)
	put(t, s, "workspace/user/note.txt", "first\nsecond\nthird\n")
	q := modelWrite("a", "write-1", "workspace/user/note.txt", "replacement", "overwrite")
	if _, err := s.ModifyForModel(t.Context(), q); !errors.Is(err, workspacefs.ErrReadRequired) {
		t.Fatal(err)
	}
	text, err := s.ReadForModel(t.Context(), "a", q.Path, 2, 1)
	if err != nil || !strings.HasPrefix(text, "second\n") || !strings.Contains(text, "offset=3") {
		t.Fatal(text, err)
	}
	other := q
	other.SessionID = "b"
	if _, err := s.ModifyForModel(t.Context(), other); !errors.Is(err, workspacefs.ErrReadRequired) {
		t.Fatal("cross-session read", err)
	}
	if err := os.WriteFile(filepath.Join(root, q.Path), []byte("external change"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ModifyForModel(t.Context(), q); !errors.Is(err, workspacefs.ErrReadRequired) {
		t.Fatal("stale read", err)
	}
	if _, err := s.ReadForModel(t.Context(), "a", q.Path, 1, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ModifyForModel(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	q.OperationID = "write-2"
	q.Content = "own second change"
	if _, err := s.ModifyForModel(t.Context(), q); err != nil {
		t.Fatal("own known update", err)
	}
	got, _ := os.ReadFile(filepath.Join(root, q.Path))
	if string(got) != q.Content {
		t.Fatal(string(got))
	}
}

func TestModelAppendReplayAfterDeleteAndRestart(t *testing.T) {
	s, root, private := testService(t)
	q := modelWrite("s", "append", "workspace/user/history.txt", "first\n", "append")
	first, err := s.ModifyForModel(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.ModifyForModel(t.Context(), q)
	if err != nil || second != first {
		t.Fatal(second, err)
	}
	data, _ := os.ReadFile(filepath.Join(root, "workspace/user/history.txt"))
	if string(data) != "first\n" {
		t.Fatal(string(data))
	}
	if err = s.Delete("workspace/user/history.txt", false); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(root, private, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if result, err := reopened.ModifyForModel(t.Context(), q); err != nil || result != first {
		t.Fatal(result, err)
	}
	if _, err = os.Stat(filepath.Join(root, "workspace/user/history.txt")); !os.IsNotExist(err) {
		t.Fatal("replay recreated file", err)
	}
	q.Content = "different"
	if _, err = reopened.ModifyForModel(t.Context(), q); !errors.Is(err, workspacefs.ErrConflict) {
		t.Fatal("identity reused", err)
	}
}

func TestModelEditUniqueAndLocations(t *testing.T) {
	s, root, _ := testService(t)
	put(t, s, "note.md", "one target\ntwo target\nthree target\n")
	q := workspacefs.ModelFileRequest{SessionID: "s", OperationID: "edit", Path: "note.md", Mode: "edit", OldText: "target", NewText: "changed"}
	if _, err := s.ReadForModel(t.Context(), "s", q.Path, 1, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ModifyForModel(t.Context(), q); err == nil || !strings.Contains(err.Error(), "ambiguous_match") {
		t.Fatal(err)
	}
	q.EndLine = 1
	result, err := s.ModifyForModel(t.Context(), q)
	if err != nil {
		t.Fatal(result, err)
	}
	data, _ := os.ReadFile(filepath.Join(root, "note.md"))
	if string(data) != "one changed\ntwo target\nthree target\n" {
		t.Fatal(string(data))
	}
	q.OperationID = "missing"
	q.OldText = "absent"
	if _, err = s.ModifyForModel(t.Context(), q); !errors.Is(err, workspacefs.ErrTextNotFound) {
		t.Fatal(err)
	}
	q.OldText = ""
	if _, err = s.ModifyForModel(t.Context(), q); !errors.Is(err, workspacefs.ErrInvalid) {
		t.Fatal(err)
	}
}

func TestModelPendingIntentNeverRepeatsWrite(t *testing.T) {
	for _, after := range []bool{false, true} {
		t.Run(map[bool]string{false: "before-effect", true: "after-effect"}[after], func(t *testing.T) {
			s, root, _ := testService(t)
			q := modelWrite("s", "interrupted", "note.txt", "new", "append")
			put(t, s, q.Path, "old")
			body, _ := json.Marshal(q)
			if err := s.saveModelRecord(modelOperationKey(q.SessionID, q.OperationID), modelFileReceipt{Signature: digest(body), Status: "pending", Result: "old receipt"}); err != nil {
				t.Fatal(err)
			}
			expected := "old"
			if after {
				expected = "oldnew"
				if err := os.WriteFile(filepath.Join(root, q.Path), []byte(expected), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.ModifyForModel(t.Context(), q); !errors.Is(err, workspacefs.ErrOutcomeUnknown) {
				t.Fatal(err)
			}
			if _, found, err := s.ModelFileReceipt(q); found || !errors.Is(err, workspacefs.ErrOutcomeUnknown) {
				t.Fatal(found, err)
			}
			data, _ := os.ReadFile(filepath.Join(root, q.Path))
			if string(data) != expected {
				t.Fatal("interrupted write replayed", string(data))
			}
		})
	}
}

func TestModelReadsWholeLinesAndNoFalseObservation(t *testing.T) {
	s, _, _ := testService(t)
	put(t, s, "unicode.txt", "中文\r\n下一行\nfinal")
	got, err := s.ReadForModel(t.Context(), "a", "unicode.txt", 2, 2)
	if err != nil || got != "下一行\nfinal" {
		t.Fatal(got, err)
	}
	if _, err = s.ReadForModel(t.Context(), "b", "unicode.txt", 4, 2); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ModifyForModel(t.Context(), modelWrite("b", "empty-read", "unicode.txt", "erase", "overwrite")); !errors.Is(err, workspacefs.ErrReadRequired) {
		t.Fatal("EOF permitted overwrite", err)
	}
	put(t, s, "large.txt", strings.Repeat("x", (64<<10)+1))
	if _, err = s.ReadForModel(t.Context(), "c", "large.txt", 1, 1); !errors.Is(err, workspacefs.ErrTooLarge) {
		t.Fatal(err)
	}
	if _, err = s.ModifyForModel(t.Context(), modelWrite("c", "large-read", "large.txt", "erase", "overwrite")); !errors.Is(err, workspacefs.ErrReadRequired) {
		t.Fatal(err)
	}
}

func TestModelLineLimitIncludesContinuation(t *testing.T) {
	data := []byte(strings.Repeat("x\n", 40<<10))
	text, err := workspacefs.Paginate(data, 1, 100000)
	if err != nil || len(text) > 64<<10 || !strings.Contains(text, "Continue with offset=") {
		t.Fatal(len(text), err)
	}
	if len(strings.Split(strings.Split(text, "\n[More")[0], "\n")) < 30000 {
		t.Fatal("bounded read omitted most available lines")
	}
}

func TestModelPathsListingAndLinks(t *testing.T) {
	s, root, _ := testService(t)
	for _, p := range []string{"workspace/user/a.txt", "workspace/user/sub/b.txt", "workspace/user/sub/deep/c.txt", "workspace/user/.hidden"} {
		put(t, s, p, "safe")
	}
	got, err := s.ReadForModel(t.Context(), "s", filepath.Join(root, "workspace/user"), 1, 10)
	if err != nil || !strings.Contains(got, "sub/b.txt") || strings.Contains(got, "deep/c.txt") || strings.Contains(got, ".hidden") {
		t.Fatal(got, err)
	}
	outside := filepath.Join(t.TempDir(), "private")
	if err = os.WriteFile(outside, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/etc/passwd", "../private", "/tmp/../../private", "link"} {
		if _, err = s.ReadForModel(t.Context(), "s", p, 1, 10); err == nil {
			t.Fatal("escaped", p)
		}
	}
	if _, err = s.ModifyForModel(t.Context(), modelWrite("s", "tmp", "tmp/job.txt", "temporary", "overwrite")); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(root, "tmp/job.txt")); err != nil {
		t.Fatal(err)
	}
}

func TestModelPersonaPreservesValidationAndConcurrentChanges(t *testing.T) {
	documents := identity.NewDocuments(t.TempDir())
	s, err := Open(documents.AssistantHome(), t.TempDir(), documents)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	q := modelWrite("s", "create", "MEMORY.md", "remember this\n", "append")
	if _, err = s.ModifyForModel(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	listing, err := s.ReadForModel(t.Context(), "s", ".", 1, 10)
	if err != nil || !strings.Contains(listing, "MEMORY.md") {
		t.Fatal(listing, err)
	}
	if _, err = s.ReadForModel(t.Context(), "s", "MEMORY.md", 1, 10); err != nil {
		t.Fatal(err)
	}
	d, err := documents.ReadPersonaDocument(persona.MemoryDocument)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = documents.SavePersonaDocument(persona.MemoryDocument, "user changed", d.Version); err != nil {
		t.Fatal(err)
	}
	q.OperationID = "stale"
	q.Mode = "overwrite"
	q.Content = "stale replacement"
	if _, err = s.ModifyForModel(t.Context(), q); !errors.Is(err, workspacefs.ErrReadRequired) {
		t.Fatal(err)
	}
	q = modelWrite("s", "invalid", "IDENTITY.md", "---\nname: [bad", "overwrite")
	if _, err = s.ModifyForModel(t.Context(), q); err == nil || errors.Is(err, workspacefs.ErrOutcomeUnknown) {
		t.Fatal("invalid identity not rejected before intent", err)
	}
	if _, found, err := s.ModelFileReceipt(q); found || err != nil {
		t.Fatal("invalid input left an intent", found, err)
	}
}

func TestAssistantHomePathAndPrivateEntries(t *testing.T) {
	user := t.TempDir()
	home := filepath.Join(user, ".sprout", "test")
	s, err := Open(home, t.TempDir(), identity.NewDocuments(home), WithUserHome(user))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	q := modelWrite("s", "create", "workspace/note.txt", "body", "overwrite")
	absolute := filepath.Join(home, q.Path)
	if text, err := s.ModifyForModel(t.Context(), q); err != nil || !strings.Contains(text, absolute) {
		t.Fatal(text, err)
	}
	for _, p := range []string{q.Path, absolute, "~/.sprout/test/workspace/note.txt"} {
		if text, err := s.ReadForModel(t.Context(), "s", p, 1, 10); err != nil || text != "body" {
			t.Fatal(p, text, err)
		}
	}
	for _, p := range []string{"~", "~/workspace/x", "/tmp/file", "/home/sprout/workspace/x", "/workspace/note.txt", "file:///workspace/note.txt", "sandbox://workspace/note.txt", home + "-other/workspace/x", home + "/workspace/../note.txt", "~/.sprout/test/../test/workspace/x", "browser/file", "BROWSER/file", "user.md/child", ".sprout-new-test"} {
		if _, err := s.ReadForModel(t.Context(), "s", p, 1, 10); !errors.Is(err, workspacefs.ErrForbidden) || !strings.Contains(err.Error(), home) {
			t.Fatalf("%q: %v", p, err)
		}
		q.Path = p
		if _, err := s.ModifyForModel(t.Context(), q); !errors.Is(err, workspacefs.ErrForbidden) {
			t.Fatal(p, err)
		}
	}
	for _, p := range []string{".", "MEMORY/day.md", "transcripts/log", "BROWSER/shot.png", "browser/shot.png", "workspace/user"} {
		if err := s.Delete(p, true); !errors.Is(err, workspacefs.ErrForbidden) {
			t.Fatal(p, err)
		}
	}
	if err := os.MkdirAll(filepath.Join(home, "browser", "session"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "browser", "session", "private.png"), []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".sprout-new-test"), []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	entries, err := s.List(t.Context(), workspacefs.Query{Path: "workspace", Extensions: []string{"txt"}})
	if err != nil || len(entries.Entries) != 1 || entries.Entries[0].Path != "workspace/note.txt" {
		t.Fatal(entries, err)
	}
	listing, err := s.ReadForModel(t.Context(), "s", ".", 1, 10)
	if err != nil || !strings.Contains(listing, absolute) || strings.Contains(listing, "browser") || strings.Contains(listing, ".sprout-new") {
		t.Fatal(listing, err)
	}
	if err := s.scanLocked(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	for p := range s.snapshot {
		if strings.HasPrefix(p, "browser") {
			t.Fatal("browser watcher leaked", p)
		}
	}
}
