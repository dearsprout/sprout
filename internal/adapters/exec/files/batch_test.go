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
	put(t, s, "workspace/empty.txt", "")
	result, err := run(t.Context(), "mixed", `const all=await Promise.all(["a","missing","empty"].map(n=>tools.file.read({path:"workspace/"+n+".txt"}))); return all.map(r=>[r.exists,r.text.length])`)
	if err != nil || !strings.Contains(result, `"result":[[true,8],[false,0],[true,0]]`) || !strings.Contains(result, `"missing":["workspace/missing.txt"]`) {
		t.Fatal(result, err)
	}
	result, err = run(t.Context(), "caught", `try {await tools.file.read({path:"workspace/no.txt",required:true})} catch(e) {return "caught"}`)
	if err != nil || !strings.Contains(result, "caught") {
		t.Fatal(result, err)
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
	for i, failure := range []string{`await tools.file.read({path:"workspace/no.txt",required:true})`, `try {await tools.file.edit({path:"workspace/no.txt",old_text:"x",new_text:"y"})}catch(e){}`, `throw Error("stop")`, `await tools.file.read({path:"../x"})`, `await tools.file.read({path:"secret.txt"})`, `await tools.file.edit({path:"workspace/b.txt",old_text:"absent",new_text:"!"})`} {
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

func TestBatchLocateThenPatch(t *testing.T) {
	s, root, _ := testService(t)
	put(t, s, "workspace/notes.txt", "人数 1\n无关内容\n预算 500\n")
	run := func(id, mode, content string) string {
		b := f.Batch{Service: s, Request: f.ModelFileRequest{SessionID: "s", OperationID: id, Path: "workspace", Mode: mode, Content: content}, Allow: func(p, op string) bool { return p == "workspace/notes.txt" }}
		result, err := b.Run(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	hits := run("locate", "tool.exec", `const {text}=await tools.file.read({path:"workspace/notes.txt"});
const lines=text.split("\n");
return lines.flatMap((s,i)=>/预算|人数/.test(s)?[[i+1,s.slice(0,160)]]:[]).slice(0,20);`)
	if !strings.Contains(hits, `[1,"人数 1"]`) || !strings.Contains(hits, `[3,"预算 500"]`) || strings.Contains(hits, "无关内容") {
		t.Fatal(hits)
	}
	run("change", "file.apply_patch", `*** Begin Patch
*** Update File: workspace/notes.txt
@@
-人数 1
+人数 2
@@
-预算 500
+预算 900
*** End Patch`)
	got, err := os.ReadFile(filepath.Join(root, "workspace/notes.txt"))
	if err != nil || string(got) != "人数 2\n无关内容\n预算 900\n" {
		t.Fatal(string(got), err)
	}
}

func TestScopedBatchPaths(t *testing.T) {
	s, root, _ := testService(t)
	put(t, s, "apps/task/index.html", "old")
	b := f.Batch{Service: s, Request: f.ModelFileRequest{SessionID: "s", OperationID: "scope", Path: "workspace", Mode: "tool.exec", Content: `
 const [dir,doc,alias]=await Promise.all([".","index.html","apps/task/index.html"].map(path=>tools.file.read({path})));
 await tools.file.edit({path:alias.path,old_text:"old",new_text:"new"});
 return [dir.text,doc.text,(await tools.file.read({path:"index.html"})).text]`},
		Resolve: func(p string) (string, error) {
			switch p {
			case ".":
				return "apps/task", nil
			case "index.html":
				return "apps/task/index.html", nil
			}
			return p, nil
		},
		Allow: func(p, op string) bool { return p == "apps/task/index.html" },
		ReadExtra: func(ctx context.Context, p string) (string, error) {
			if p != "apps/task" {
				return "", f.ErrForbidden
			}
			return s.ReadForModel(ctx, "s", p, 1, 2000)
		}}
	result, err := b.Run(t.Context())
	if err != nil || !strings.Contains(result, "new") || len(b.Docs) != 1 {
		t.Fatal(result, err)
	}
	data, err := os.ReadFile(filepath.Join(root, "apps/task/index.html"))
	if err != nil || string(data) != "new" {
		t.Fatal(err, string(data))
	}
}
