package tools

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	fileexec "github.com/dearsprout/sprout/internal/adapters/exec/files"
	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	artifactstools "github.com/dearsprout/sprout/internal/features/artifacts/tools"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func independentHostRegistry(t *testing.T, root, private string) (*Registry, workspacefs.Service) {
	t.Helper()
	f, err := fileexec.Open(root, private, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return New(nil, nil, nil, nil, nil, nil, WithWorkspaceFiles(f)), f
}

func independentHostCall(t *testing.T, r *Registry, w workdata.Work, name, id string, args map[string]any) assistantdata.Result {
	t.Helper()
	b, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return r.ExecuteAuthorized(t.Context(), w, rttool.Call{ToolCall: llm.ToolCall{Arguments: string(b), ID: id, Name: name}, Step: 1}, permissions.Action{})
}

func TestIndependentHostEmptyAndWhitespaceContract(t *testing.T) {
	for _, tc := range []struct{ Name, initial, tool, content, old, replacement, want string }{
		{Name: "delete exact match", initial: "before target after", tool: "file.edit", old: "target", replacement: "", want: "before  after"},
		{Name: "replace whitespace", initial: "a  b", tool: "file.edit", old: "  ", replacement: "-", want: "a-b"},
		{Name: "empty overwrite", initial: "existing", tool: "file.write", content: "", want: ""},
		{Name: "whitespace overwrite", initial: "existing", tool: "file.write", content: " \n\t", want: " \n\t"},
	} {
		t.Run(tc.Name, func(t *testing.T) {
			root := t.TempDir()
			r, _ := independentHostRegistry(t, root, t.TempDir())
			if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte(tc.initial), 0600); err != nil {
				t.Fatal(err)
			}
			w := workdata.Work{Submission: workdata.Submission{ID: "work", SessionID: "session", Kind: "chat"}}
			read := independentHostCall(t, r, w, "file.read", "observe", map[string]any{"path": "note.txt"})
			if read.Outcome != toolresult.ToolCompleted || read.Content != tc.initial {
				t.Fatal(read)
			}
			a := map[string]any{"path": "note.txt"}
			if tc.tool == "file.edit" {
				a["old_text"], a["new_text"] = tc.old, tc.replacement
			} else {
				a["content"] = tc.content
			}
			out := independentHostCall(t, r, w, tc.tool, "change", a)
			if out.Outcome != toolresult.ToolCompleted {
				t.Fatalf("valid file operation rejected: %+v", out)
			}
			got, err := os.ReadFile(filepath.Join(root, "note.txt"))
			if err != nil || string(got) != tc.want {
				t.Fatalf("got %q, want %q, err %v", got, tc.want, err)
			}
		})
	}
}

func TestIndependentHostRestartRecoveryAndIdentity(t *testing.T) {
	root, private := t.TempDir(), t.TempDir()
	r, files := independentHostRegistry(t, root, private)
	w := workdata.Work{Submission: workdata.Submission{ID: "work", SessionID: "session", Kind: "chat"}}
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"path":"a.txt","content":"one\n","mode":"append"}`, ID: "call", Name: "file.write"}, Step: 3}
	out := r.ExecuteAuthorized(t.Context(), w, call, permissions.Action{})
	if out.Outcome != toolresult.ToolCompleted || !strings.HasPrefix(out.Content, "Wrote ") {
		t.Fatal(out)
	}
	if err := files.Delete("a.txt", false); err != nil {
		t.Fatal(err)
	}
	if err := files.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, _ := independentHostRegistry(t, root, private)
	got, found, err := restarted.RecoverInterruptedEffect(t.Context(), w, call)
	if err != nil || !found || got != out.Content {
		t.Fatal(got, found, err)
	}
	if _, err = os.Stat(filepath.Join(root, "a.txt")); !os.IsNotExist(err) {
		t.Fatal("recreated on recovery", err)
	}
	for _, change := range []string{"session", "work", "round", "call", "arguments", "role"} {
		t.Run(change, func(t *testing.T) {
			other, altered := w, call
			switch change {
			case "session":
				other.SessionID = "other"
			case "work":
				other.ID = "other"
			case "round":
				altered.Step++
			case "call":
				altered.ID = "other"
			case "arguments":
				altered.Arguments = `{"path":"a.txt","content":"different","mode":"append"}`
			case "role":
				other.Kind = "subagent"
				other.DelegationRole = workdata.DelegationBrowser
			}
			if _, found, err := restarted.RecoverInterruptedEffect(t.Context(), other, altered); err != nil || found {
				t.Fatal("foreign recovery accepted", found, err)
			}
		})
	}
	other, _ := independentHostRegistry(t, t.TempDir(), t.TempDir())
	if _, found, err := other.RecoverInterruptedEffect(t.Context(), w, call); err != nil || found {
		t.Fatal("cross-instance recovery", found, err)
	}
}

func TestIndependentHostPlainTextAndRejectedParameters(t *testing.T) {
	root := t.TempDir()
	r, _ := independentHostRegistry(t, root, t.TempDir())
	w := workdata.Work{Submission: workdata.Submission{ID: "work", SessionID: "session", Kind: "chat"}}
	text := "{\"error\":\"this is file content\"}\n中文\t\"quote\"\\slash\n"
	if err := os.WriteFile(filepath.Join(root, "plain.txt"), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	out := independentHostCall(t, r, w, "file.read", "read", map[string]any{"path": "plain.txt"})
	if out.Outcome != toolresult.ToolCompleted || out.Content != text {
		t.Fatalf("text serialized incorrectly: %+v", out)
	}
	for _, args := range []map[string]any{{"path": "plain.txt", "offset": 1.5}, {"path": "plain.txt", "offset": 0}, {"path": "plain.txt", "limit": 10001}, {"path": "plain.txt", "session_id": "other"}, {"path": "plain.txt", "operation_id": "forged"}} {
		if out := independentHostCall(t, r, w, "file.read", "invalid", args); out.Outcome == toolresult.ToolCompleted {
			t.Fatal("invalid input accepted", out)
		}
	}
}

func TestIndependentHostPendingRecoveryRemainsUnknown(t *testing.T) {
	root, private := t.TempDir(), t.TempDir()
	r, _ := independentHostRegistry(t, root, private)
	w := workdata.Work{Submission: workdata.Submission{ID: "work", SessionID: "session", Kind: "chat"}}
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"path":"note.txt","content":"addition","mode":"append"}`, ID: "interrupted", Name: "file.write"}, Step: 4}
	a, err := rttool.ParseArguments(r.Entries.Get("file.write").Fields, call.Arguments)
	if err != nil {
		t.Fatal(err)
	}
	q := artifactstools.ModelFileRequest(assistantdata.Invocation{Work: w, Call: call}, a)
	body, _ := json.Marshal(q)
	receipt, _ := json.Marshal(map[string]string{"signature": fmt.Sprintf("%x", sha256.Sum256(body)), "status": "pending", "result": "synthetic pre-crash receipt"})
	key := fmt.Sprintf("model-op-%x.json", sha256.Sum256([]byte(q.SessionID+"\x00"+q.OperationID)))
	if err = os.WriteFile(filepath.Join(private, "receipts", key), receipt, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "note.txt"), []byte("oldaddition"), 0600); err != nil {
		t.Fatal(err)
	}
	if result, found, err := r.RecoverInterruptedEffect(t.Context(), w, call); err != nil || found || result != "" {
		t.Fatal(result, found, err)
	}
	out := r.ExecuteAuthorized(t.Context(), w, call, permissions.Action{})
	if out.Outcome != toolresult.ToolUnknown || !strings.Contains(out.Content, "outcome is unknown") {
		t.Fatal(out)
	}
	if got, err := os.ReadFile(filepath.Join(root, "note.txt")); err != nil || string(got) != "oldaddition" {
		t.Fatal("pending operation replayed", string(got), err)
	}
}

func TestFileProgrammingRegistry(t *testing.T) {
	root := t.TempDir()
	r, _ := independentHostRegistry(t, root, t.TempDir())
	w := workdata.Work{Submission: workdata.Submission{ID: "work", SessionID: "s", Kind: "chat"}}
	call := func(name, id string, args map[string]any) string {
		out := independentHostCall(t, r, w, name, id, args)
		if out.Outcome != toolresult.ToolCompleted {
			t.Fatal(name, out.Content)
		}
		return out.Content
	}
	p := "workspace/notes.txt"
	call("file.write", "write", map[string]any{"path": p, "content": "red\nred\n"})
	call("file.read", "read", map[string]any{"path": p})
	call("file.edit", "edit", map[string]any{"path": p, "old_string": "red", "new_string": "green", "start_line": 2})
	call("file.apply_patch", "patch", map[string]any{"patch": "*** Begin Patch\n*** Update File: workspace/notes.txt\n@@\n-red\n+blue\n green\n*** End Patch"})
	args := map[string]any{"code": `const p="workspace/notes.txt";const {text}=await tools.file.read({path:p});await tools.file.write({path:p,content:text+"end"});return text.length;`}
	for range 2 {
		call("tool.exec", "script", args)
	}
	if got := call("file.read", "after", map[string]any{"path": p}); got != "blue\ngreen\nend" {
		t.Fatal(got)
	}
	for _, code := range []string{`return tools.file.read({path:"MEMORY.md"})`, `return tools.process.exec({command:"pwd"})`, `return tools.file.write({path:"apps/other/index.html",content:"x"})`} {
		if out := independentHostCall(t, r, w, "tool.exec", code, map[string]any{"code": code}); out.Outcome == toolresult.ToolCompleted {
			t.Fatal("unexpected access", out.Content)
		}
	}
}
