package assistant

import (
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"

	fileexec "github.com/dearsprout/sprout/internal/adapters/exec/files"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"encoding/json"

	inference "github.com/dearsprout/sprout/internal/adapters/model"

	"os"
	"path/filepath"
	"strings"
	"testing"

	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

// Exercise the real runtime recovery branch using a synthetic in-memory
// checkpoint store, real temporary file receipts, and no model or database.
func TestIndependentHostRuntimeInterruptedRecovery(t *testing.T) {
	for _, name := range []string{"file.write", "file.edit"} {
		for _, stage := range []string{"completed-deleted", "pending-after-effect", "missing-receipt"} {
			t.Run(name+"/"+stage, func(t *testing.T) {
				root, private := t.TempDir(), t.TempDir()
				files, err := fileexec.Open(root, private, nil)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { files.Close() })
				if err = os.WriteFile(filepath.Join(root, "note.txt"), []byte("target\ntarget\n"), 0600); err != nil {
					t.Fatal(err)
				}
				w := workdata.Work{Submission: workdata.Submission{ID: "independent-work", SessionID: "independent-session", Kind: "chat"}}
				call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"path":"note.txt","content":"addition\n","mode":"append"}`, ID: "effect", Name: name}, Step: 7}
				if name == "file.edit" {
					if _, err := files.ReadForModel(t.Context(), w.SessionID, "note.txt", 1, 10); err != nil {
						t.Fatal(err)
					}
					call.Arguments = `{"path":"note.txt","start_line":1,"end_line":1,"old_text":"target","new_text":"replacement"}`
				}
				store := &workStore{}
				r := newTestRuntime(store, inference.Config{}, nil, nil, nil, nil, toolspkg.WithWorkspaceFiles(files))
				completed := ""
				if stage != "missing-receipt" {
					out := invokeAuthorized(r.tools, t.Context(), w, call, permissions.Action{})
					if out.Outcome != toolresult.ToolCompleted {
						t.Fatal(out)
					}
					completed = out.Content
					if stage == "completed-deleted" {
						if err = files.Delete("note.txt", false); err != nil {
							t.Fatal(err)
						}
					} else {
						paths, err := filepath.Glob(filepath.Join(private, "receipts", "model-op-*.json"))
						if err != nil || len(paths) != 1 {
							t.Fatal(paths, err)
						}
						body, err := os.ReadFile(paths[0])
						if err != nil {
							t.Fatal(err)
						}
						var record map[string]any
						if err = json.Unmarshal(body, &record); err != nil {
							t.Fatal(err)
						}
						record["status"] = "pending"
						body, err = json.Marshal(record)
						if err != nil {
							t.Fatal(err)
						}
						if err = os.WriteFile(paths[0], body, 0600); err != nil {
							t.Fatal(err)
						}
					}
				}
				before, _ := os.ReadFile(filepath.Join(root, "note.txt"))
				checkpoint := runFixture{Version: 1,
					System:           "synthetic recovery",
					Rounds:           call.Step,
					Pending:          []rttool.Call{call},
					Messages:         []runagent.Item{runagent.Assistant("", []rttool.Call{call}...)},
					LoadedNamespaces: []string{"file"},
				}
				checkpoint.BeginTool(call.ID, true)
				raw, err := json.Marshal(checkpoint)
				if err != nil {
					t.Fatal(err)
				}
				checkpoint, err = decodeTurnFixture(raw)
				if err != nil {
					t.Fatal(err)
				}
				if err = files.Close(); err != nil {
					t.Fatal(err)
				}
				files, err = fileexec.Open(root, private, nil)
				if err != nil {
					t.Fatal(err)
				}
				r = newTestRuntime(store, inference.Config{}, nil, nil, nil, nil, toolspkg.WithWorkspaceFiles(files))
				if err = r.executeTool(t.Context(), w, &checkpoint); err != nil {
					t.Fatal(err)
				}
				last := store.last.Messages[len(store.last.Messages)-1]
				if last.CallID() != call.ID || last.ToolRound != call.Step || len(store.last.Pending) != 0 || store.last.ToolInFlight != "" {
					t.Fatalf("invalid checkpoint settlement: %+v", store.last)
				}
				if stage == "completed-deleted" {
					if last.ToolOutcome != toolresult.ToolCompleted || last.Text() != completed || len(store.last.Effects) != 1 || len(store.last.Uncertain) != 0 {
						t.Fatalf("completed receipt not recovered: %+v", store.last)
					}
					if _, err = os.Stat(filepath.Join(root, "note.txt")); !os.IsNotExist(err) {
						t.Fatal("completed replay recreated file", err)
					}
				} else {
					if last.ToolOutcome != toolresult.ToolUnknown || !strings.Contains(last.Text(), "previous execution was interrupted") || len(store.last.Effects) != 0 || len(store.last.Uncertain) != 1 {
						t.Fatalf("unknown receipt not preserved: %+v", store.last)
					}
					after, err := os.ReadFile(filepath.Join(root, "note.txt"))
					if err != nil || string(after) != string(before) {
						t.Fatal("runtime replayed interrupted side effect", string(after), err)
					}
				}
			})
		}
	}
}
