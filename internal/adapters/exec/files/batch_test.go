package files

import (
	"context"
	f "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProgramJournal(t *testing.T) {
	s, root, _ := testService(t)
	put(t, s, "workspace/a.txt", "one\ntwo\n")
	put(t, s, "workspace/b.txt", "B")
	run := func(ctx context.Context, id, code string) (string, error) {
		b := f.Batch{Service: s, Request: f.ModelFileRequest{SessionID: "s", OperationID: id, Path: "workspace", Mode: "tool.exec", Content: code}, Allow: func(p, op string) bool { return strings.HasPrefix(p, "workspace/") }}
		return b.Run(ctx)
	}
	const code = `const [a,b]=await Promise.all(["a","b"].map(n=>tools.file.read({path:"workspace/"+n+".txt"})));
 await tools.file.write({path:a.path,content:a.text+b.text});
 await tools.file.edit({path:a.path,old_string:"two",new_string:"TWO"});
 return (await tools.file.read({path:a.path})).text`
	for range 2 {
		result, err := run(t.Context(), "run", code)
		if err != nil || !strings.Contains(result, "TWO") {
			t.Fatal(result, err)
		}
	}
	for i, failure := range []string{`throw Error("stop")`, `await tools.file.read({path:"../x"})`, `await tools.file.read({path:"secret.txt"})`, `await tools.file.edit({path:"workspace/b.txt",old_text:"absent",new_text:"!"})`} {
		if _, err := run(t.Context(), string(rune('a'+i)), `await tools.file.write({path:"workspace/a.txt",content:"wrong"});`+failure); err == nil {
			t.Fatal(failure)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := run(ctx, "timeout", "while(true){}"); err == nil {
		t.Fatal("timeout")
	}
	raw, _ := os.ReadFile(filepath.Join(root, "workspace/a.txt"))
	if string(raw) != "one\nTWO\nB" {
		t.Fatal(string(raw))
	}
}
func TestPatchConflict(t *testing.T) {
	s, root, _ := testService(t)
	put(t, s, "workspace/a.txt", "one\ntwo\n")
	_, err := s.ReadForModel(t.Context(), "s", "workspace/a.txt", 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	patch := func(id, needle string) error {
		b := f.Batch{Service: s, Request: f.ModelFileRequest{SessionID: "s", OperationID: id, Path: "workspace", Mode: "file.apply_patch", Content: "*** Begin Patch\n*** Add File: workspace/b.txt\n+B\n*** Update File: workspace/a.txt\n@@\n one\n-" + needle + "\n+TWO\n*** End Patch"}, Allow: func(p, op string) bool { return true }}
		_, err := b.Run(t.Context())
		return err
	}
	if patch("bad", "missing") == nil {
		t.Fatal("conflict")
	}
	if _, err := os.Stat(filepath.Join(root, "workspace/b.txt")); !os.IsNotExist(err) {
		t.Fatal("partial write")
	}
	if err := patch("ok", "two"); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(root, "workspace/a.txt"))
	if string(raw) != "one\nTWO\n" {
		t.Fatal(string(raw))
	}
}

func TestBatchRejectsChangedSnapshot(t *testing.T) {
	s, root, _ := testService(t)
	put(t, s, "workspace/one.txt", "before")
	b := f.Batch{Service: s, Request: f.ModelFileRequest{SessionID: "s", OperationID: "stale", Path: "workspace", Mode: "file.apply_patch"}, Allow: func(p, op string) bool { return strings.HasPrefix(p, "workspace/") }}
	if _, err := s.ReadForModel(t.Context(), "s", "workspace/one.txt", 1, 10); err != nil {
		t.Fatal(err)
	}
	if err := b.Patch(t.Context(), "*** Begin Patch\n*** Update File: workspace/one.txt\n*** Move to: workspace/two.txt\n@@\n-before\n+after\n*** End Patch"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "workspace/one.txt"), []byte("user"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.CommitText(t.Context(), b.Request, b.Docs, ""); err != f.ErrReadRequired {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "workspace/two.txt")); !os.IsNotExist(err) {
		t.Fatal("partial move")
	}
	if got, err := os.ReadFile(filepath.Join(root, "workspace/one.txt")); err != nil || string(got) != "user" {
		t.Fatal(string(got), err)
	}
}

func TestBatchReplaceRange(t *testing.T) {
	src := []byte("a a\na a\na a")
	q := f.ModelFileRequest{OldText: "a", NewText: "改", StartLine: 2, EndLine: 2, ReplaceAll: true}
	if out, n, err := f.ReplaceText(src, q); err != nil || n != 2 || string(out) != "a a\n改 改\na a" {
		t.Fatal(string(out), n, err)
	}
	q.StartLine = 3
	if _, _, err := f.ReplaceText(src, q); err == nil {
		t.Fatal("invalid range")
	}
}
