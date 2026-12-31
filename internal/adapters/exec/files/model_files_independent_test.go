package files

import (
	"encoding/json"
	"errors"
	"fmt"
	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	"github.com/dearsprout/sprout/internal/features/identity"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func independentModelService(t *testing.T, root, private string, persona workspacefs.PersonaStore) *Service {
	t.Helper()
	s, err := Open(root, private, persona)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func independentModelPut(t *testing.T, root, p, body string) {
	t.Helper()
	filename := filepath.Join(root, p)
	if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func independentModelRequest(mode, id string) workspacefs.ModelFileRequest {
	return workspacefs.ModelFileRequest{SessionID: "session", OperationID: id, Path: "note.txt", Mode: mode, Content: "new"}
}

func TestIndependentModelObservationIsolationAndStaleMutation(t *testing.T) {
	for _, mode := range []string{"append", "edit"} {
		t.Run(mode, func(t *testing.T) {
			root, private := t.TempDir(), t.TempDir()
			s := independentModelService(t, root, private, nil)
			independentModelPut(t, root, "note.txt", "old target")
			if _, err := s.ReadForModel(t.Context(), "session", "note.txt", 1, 1); err != nil {
				t.Fatal(err)
			}
			q := independentModelRequest("overwrite", "overwrite")
			other := q
			other.SessionID = "different"
			if _, err := s.ModifyForModel(t.Context(), other); !errors.Is(err, workspacefs.ErrReadRequired) {
				t.Fatal("cross-session observation", err)
			}
			root2 := t.TempDir()
			s2 := independentModelService(t, root2, t.TempDir(), nil)
			independentModelPut(t, root2, "note.txt", "old target")
			if _, err := s2.ModifyForModel(t.Context(), q); !errors.Is(err, workspacefs.ErrReadRequired) {
				t.Fatal("cross-instance observation", err)
			}
			independentModelPut(t, root, "note.txt", "user changed target")
			mutate := independentModelRequest(mode, "mutate")
			mutate.OldText = "target"
			mutate.NewText = "replacement"
			if _, err := s.ModifyForModel(t.Context(), mutate); mode == "edit" && !errors.Is(err, workspacefs.ErrReadRequired) || mode == "append" && err != nil {
				t.Fatal(err)
			}
			if _, err := s.ModifyForModel(t.Context(), q); !errors.Is(err, workspacefs.ErrReadRequired) {
				t.Fatal("stale observation renewed", err)
			}
			if _, err := s.ReadForModel(t.Context(), "session", filepath.Join(root, "note.txt"), 1, 1); err != nil {
				t.Fatal(err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s = independentModelService(t, root, private, nil)
			if _, err := s.ModifyForModel(t.Context(), q); err != nil {
				t.Fatal("observation lost after reopen", err)
			}
		})
	}
}

func TestIndependentModelPendingAndCompletedRestart(t *testing.T) {
	for _, stage := range []string{"pending-before", "pending-after", "completed-deleted"} {
		t.Run(stage, func(t *testing.T) {
			root, private := t.TempDir(), t.TempDir()
			s := independentModelService(t, root, private, nil)
			q := independentModelRequest("append", "id")
			independentModelPut(t, root, q.Path, "old")
			want := "old"
			expectedResult := ""
			if stage == "completed-deleted" {
				var err error
				expectedResult, err = s.ModifyForModel(t.Context(), q)
				if err != nil {
					t.Fatal(err)
				}
				if err = s.Delete(q.Path, false); err != nil {
					t.Fatal(err)
				}
			} else {
				body, _ := json.Marshal(q)
				if err := s.saveModelRecord(modelOperationKey(q.SessionID, q.OperationID), modelFileReceipt{Signature: digest(body), Status: "pending", Result: "synthetic pending"}); err != nil {
					t.Fatal(err)
				}
				if stage == "pending-after" {
					want = "oldnew"
					independentModelPut(t, root, q.Path, want)
				}
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s = independentModelService(t, root, private, nil)
			result, found, err := s.ModelFileReceipt(q)
			if stage == "completed-deleted" {
				if err != nil || !found || result != expectedResult {
					t.Fatal(result, found, err)
				}
			} else if found || !errors.Is(err, workspacefs.ErrOutcomeUnknown) {
				t.Fatal(result, found, err)
			}
			result, err = s.ModifyForModel(t.Context(), q)
			if stage == "completed-deleted" {
				if err != nil || result != expectedResult {
					t.Fatal(result, err)
				}
				if _, err = os.Stat(filepath.Join(root, q.Path)); !os.IsNotExist(err) {
					t.Fatal("replay recreated deleted file", err)
				}
			} else {
				if !errors.Is(err, workspacefs.ErrOutcomeUnknown) {
					t.Fatal(err)
				}
				got, e := os.ReadFile(filepath.Join(root, q.Path))
				if e != nil || string(got) != want {
					t.Fatal(string(got), e)
				}
			}
			q.Content = "changed"
			if _, err = s.ModifyForModel(t.Context(), q); !errors.Is(err, workspacefs.ErrConflict) {
				t.Fatal("identity conflict ignored", err)
			}
		})
	}
}

func TestIndependentModelExactEditAndNoSyntheticRead(t *testing.T) {
	root := t.TempDir()
	s := independentModelService(t, root, t.TempDir(), nil)
	independentModelPut(t, root, "note.txt", "A target\nB target\nC target")
	q := independentModelRequest("edit", "edit")
	q.OldText = "target"
	q.NewText = ""
	if _, err := s.ModifyForModel(t.Context(), q); !errors.Is(err, workspacefs.ErrReadRequired) {
		t.Fatal(err)
	}
	if _, err := s.ReadForModel(t.Context(), "session", q.Path, 1, 10); err != nil {
		t.Fatal(err)
	}
	q.EndLine = 1
	result, err := s.ModifyForModel(t.Context(), q)
	if err != nil {
		t.Fatal(result, err)
	}
	got, e := os.ReadFile(filepath.Join(root, q.Path))
	if e != nil || string(got) != "A \nB target\nC target" {
		t.Fatal(string(got), e)
	}
	s.Close()
	s = independentModelService(t, root, t.TempDir(), nil)
	if _, err = s.ModifyForModel(t.Context(), independentModelRequest("overwrite", "overwrite")); !errors.Is(err, workspacefs.ErrReadRequired) {
		t.Fatal("edit forged observation", err)
	}
	q = independentModelRequest("append", "new")
	q.Path = "new.txt"
	if _, err = s.ModifyForModel(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	q.Mode = "overwrite"
	q.OperationID = "later"
	if _, err = s.ModifyForModel(t.Context(), q); !errors.Is(err, workspacefs.ErrReadRequired) {
		t.Fatal("create forged observation", err)
	}
}

func TestIndependentModelPersonaVersionAndHardLinks(t *testing.T) {
	t.Run("same content newer revision", func(t *testing.T) {
		home := t.TempDir()
		d := identity.NewDocuments(home)
		s := independentModelService(t, home, t.TempDir(), d)
		independentModelPut(t, home, "MEMORY.md", "same content")
		if _, err := s.ReadForModel(t.Context(), "session", "MEMORY.md", 1, 5); err != nil {
			t.Fatal(err)
		}
		future := time.Now().Add(time.Hour)
		if err := os.Chtimes(filepath.Join(home, "MEMORY.md"), future, future); err != nil {
			t.Fatal(err)
		}
		q := independentModelRequest("overwrite", "persona")
		q.Path = "MEMORY.md"
		if _, err := s.ModifyForModel(t.Context(), q); !errors.Is(err, workspacefs.ErrReadRequired) {
			t.Fatal("persona revision ignored", err)
		}
	})
	t.Run("hard linked persona", func(t *testing.T) {
		home, outside := t.TempDir(), t.TempDir()
		independentModelPut(t, outside, "source.txt", "synthetic outside persona")
		if err := os.Link(filepath.Join(outside, "source.txt"), filepath.Join(home, "MEMORY.md")); err != nil {
			t.Fatal(err)
		}
		s := independentModelService(t, home, t.TempDir(), identity.NewDocuments(home))
		if got, err := s.ReadForModel(t.Context(), "session", "MEMORY.md", 1, 5); err == nil {
			t.Fatalf("persona hard link leaked outside bytes: %q", got)
		}
		q := independentModelRequest("append", "persona-link")
		q.Path = "MEMORY.md"
		if _, err := s.ModifyForModel(t.Context(), q); err == nil {
			t.Fatal("persona hard link accepted mutation")
		}
	})
}

func TestIndependentModelPathAndFileTypes(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	s := independentModelService(t, root, t.TempDir(), nil)
	independentModelPut(t, outside, "source.txt", "synthetic outside")
	if err := os.Link(filepath.Join(outside, "source.txt"), filepath.Join(root, "hard")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "linked-dir")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "missing"), filepath.Join(root, "dangling")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"hard", "linked-dir/source.txt", "dangling", "../source.txt", "/etc/passwd", "/home/sprout/../source.txt", "/tmp/../source.txt", ".sprout-private/receipt"} {
		t.Run(p, func(t *testing.T) {
			if got, err := s.ReadForModel(t.Context(), "session", p, 1, 5); err == nil {
				t.Fatal("forbidden read", got)
			}
			q := independentModelRequest("append", "path-"+p)
			q.Path = p
			if _, err := s.ModifyForModel(t.Context(), q); err == nil {
				t.Fatal("forbidden write", p)
			}
		})
	}
	q := independentModelRequest("overwrite", "tmp")
	q.Path = "tmp/independent.txt"
	if _, err := s.ModifyForModel(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(root, "tmp/independent.txt")); err != nil || string(got) != "new" {
		t.Fatal(string(got), err)
	}
}

func TestIndependentModelDocumentFormatsDoNotAuthorizeOverwrite(t *testing.T) {
	for _, tc := range []struct{ name, body string }{{"note.pdf", "%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\n%%EOF\n"}, {"note.rtf", `{\rtf1\ansi raw document}`}, {"note.png", "\x89PNG\r\n\x1a\n"}, {"note.bin", "text\x00hidden"}} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			s := independentModelService(t, root, t.TempDir(), nil)
			independentModelPut(t, root, tc.name, tc.body)
			if got, err := s.ReadForModel(t.Context(), "session", tc.name, 1, 20); !errors.Is(err, workspacefs.ErrUnsupported) {
				t.Errorf("unsupported document exposed as text: %q %v", got, err)
			}
			q := independentModelRequest("overwrite", "overwrite")
			q.Path = tc.name
			if _, err := s.ModifyForModel(t.Context(), q); !errors.Is(err, workspacefs.ErrReadRequired) {
				t.Errorf("unsupported read authorized overwrite: %v", err)
			}
		})
	}
}

func TestIndependentModelReadOutputBudgets(t *testing.T) {
	t.Run("continuation counts toward byte limit", func(t *testing.T) {
		root := t.TempDir()
		s := independentModelService(t, root, t.TempDir(), nil)
		independentModelPut(t, root, "note.txt", strings.Repeat("x", (64<<10)-1)+"\nsecond\n")
		out, err := s.ReadForModel(t.Context(), "session", "note.txt", 1, 10)
		if !errors.Is(err, workspacefs.ErrTooLarge) || out != "" {
			t.Fatalf("oversized complete line should fail without a partial read: %d bytes, %v", len(out), err)
		}
	})
	t.Run("persona entries count toward listing limit", func(t *testing.T) {
		root := t.TempDir()
		s := independentModelService(t, root, t.TempDir(), identity.NewDocuments(root))
		for i := 0; i < 996; i++ {
			independentModelPut(t, root, fmt.Sprintf("item-%04d.txt", i), "x")
		}
		for _, name := range workspacefs.PersonaNames() {
			independentModelPut(t, root, name, "valid text")
		}
		out, err := s.ReadForModel(t.Context(), "session", ".", 1, 10)
		if !errors.Is(err, workspacefs.ErrTooLarge) || out != "" {
			t.Fatalf("over-budget listing should fail: %d entries, %v", len(strings.Split(out, "\n")), err)
		}
	})
}
