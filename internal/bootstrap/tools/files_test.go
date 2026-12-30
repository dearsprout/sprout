package tools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	documentread "github.com/dearsprout/sprout/internal/adapters/document/read"
	fileexec "github.com/dearsprout/sprout/internal/adapters/exec/files"
	"github.com/dearsprout/sprout/internal/features/tool/discovery"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func TestModelFilesUseRealFilesystemAndDurableReceipts(t *testing.T) {
	root, private := t.TempDir(), t.TempDir()
	files, err := fileexec.Open(root, private, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	r := New(nil, nil, nil, nil, nil, nil, WithWorkspaceFiles(files))
	work := workdata.Work{Submission: workdata.Submission{ID: "work", SessionID: "session", Kind: "chat"}}
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"path":"workspace/user/test.txt","content":"first\n","mode":"append"}`, ID: "first", Name: "file.write"}, Step: 1}
	result := r.ExecuteAuthorized(t.Context(), work, call, permissions.Action{})
	if result.Outcome != toolresult.ToolCompleted || !strings.HasPrefix(result.Content, "Wrote ") {
		t.Fatal(result)
	}
	read := r.Execute(t.Context(), work, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"path":"` + root + `/workspace/user/test.txt"}`, ID: "read", Name: "file.read"}, Step: 2})
	if read != "first\n" {
		t.Fatalf("text was escaped or not read: %q", read)
	}
	if err = files.Delete("workspace/user/test.txt", false); err != nil {
		t.Fatal(err)
	}
	receipt, found, err := r.RecoverInterruptedEffect(t.Context(), work, call)
	if err != nil || !found || receipt != result.Content {
		t.Fatal(receipt, found, err)
	}
	if _, err = os.Stat(filepath.Join(root, "workspace/user/test.txt")); !os.IsNotExist(err) {
		t.Fatal("recovery recreated file")
	}
	other := work
	other.SessionID = "another"
	if _, found, err = r.RecoverInterruptedEffect(t.Context(), other, call); err != nil || found {
		t.Fatal("cross-session receipt", found, err)
	}
	call.Step = 3
	if _, found, err = r.RecoverInterruptedEffect(t.Context(), work, call); err != nil || found {
		t.Fatal("cross-round receipt", found, err)
	}
}

func TestModelFileSchemasAndRoleRestrictions(t *testing.T) {
	files, err := fileexec.Open(t.TempDir(), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	r := New(nil, nil, nil, nil, nil, nil, WithWorkspaceFiles(files))
	work := workdata.Work{Submission: workdata.Submission{Kind: "chat", SessionID: "s"}}
	result := r.Execute(t.Context(), work, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"paths":["file"]}`, Name: discovery.LoadToolNamespace}})
	if !strings.Contains(result, `"name":"file.read"`) || !strings.Contains(result, `"name":"file.edit"`) {
		t.Fatal(result)
	}
	for _, role := range []string{workdata.DelegationBrowser, workdata.DelegationPublicResearch} {
		work.Kind = "subagent"
		work.DelegationRole = role
		if result := r.ExecuteAuthorized(t.Context(), work, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"path":"."}`, Name: "file.read"}}, permissions.Action{}); result.Outcome != toolresult.ToolNotDispatched {
			t.Fatal(role, result)
		}
	}
	work.Kind = "chat"
	work.DelegationRole = ""
	for _, args := range []map[string]any{{"path": "a", "old_text": "", "new_text": "x"}, {"path": "/etc/passwd", "old_text": "root", "new_text": "x"}} {
		body, _ := json.Marshal(args)
		out := r.Execute(t.Context(), work, rttool.Call{ToolCall: llm.ToolCall{Arguments: string(body), Name: "file.edit"}})
		if !strings.Contains(out, `"error"`) {
			t.Fatal(out)
		}
	}
	without := New(nil, nil, nil, nil, nil, nil)
	for _, spec := range without.Specs(t.Context(), work) {
		if spec.Name == "file.read" || spec.Name == "file.write" || spec.Name == "file.edit" {
			t.Fatal("unconfigured tool exposed")
		}
	}
}

func TestWorkspaceImagePathsUseAssistantHome(t *testing.T) {
	user := t.TempDir()
	root := filepath.Join(user, ".sprout", "assistant")
	files, err := fileexec.Open(root, t.TempDir(), nil, fileexec.WithUserHome(user))
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	path := filepath.Join(root, "workspace", "icon.svg")
	if err := os.WriteFile(path, []byte("<svg/>"), 0600); err != nil {
		t.Fatal(err)
	}
	r := New(nil, nil, nil, nil, nil, nil, WithWorkspaceFiles(files)).artifactsTools()
	for _, source := range []string{"workspace/icon.svg", path, "~/.sprout/assistant/workspace/icon.svg"} {
		data, svg, err := r.ReadSessionImage(t.Context(), "session", source)
		if err != nil || !svg || string(data) != "<svg/>" {
			t.Fatal(source, svg, err)
		}
	}
	for _, source := range []string{"/workspace/icon.svg", "~/workspace/icon.svg", "file:///workspace/icon.svg", "sandbox://workspace/icon.svg"} {
		if _, svg, err := r.ReadSessionImage(t.Context(), "session", source); err == nil || svg || !strings.Contains(err.Error(), root) {
			t.Fatal(source, svg, err)
		}
	}
}

func TestFileReadDocumentSupport(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		var opts []fileexec.Option
		if enabled {
			opts = append(opts, fileexec.WithDocumentReader(documentread.New(filepath.Join(t.TempDir(), "decoder"))))
		}
		root := t.TempDir()
		files, err := fileexec.Open(root, t.TempDir(), nil, opts...)
		if err != nil {
			t.Fatal(err)
		}
		defer files.Close()
		r := New(nil, nil, nil, nil, nil, nil, WithWorkspaceFiles(files))
		work := workdata.Work{Submission: workdata.Submission{Kind: "chat", SessionID: "s"}}
		guide := r.Execute(t.Context(), work, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"paths":["file"]}`, Name: discovery.LoadToolNamespace}})
		if strings.Contains(guide, "此版本不支持读取 PDF") == enabled || strings.Contains(guide, "会转为纯文字") != enabled {
			t.Fatal(guide)
		}
		if enabled {
			continue
		}
		for _, filename := range []string{"test.pdf", "test.docx", "test.xlsx", "test.pptx", "test.epub", "test.txt"} {
			if err := os.WriteFile(filepath.Join(root, filename), []byte("sample"), 0600); err != nil {
				t.Fatal(err)
			}
			read := r.Execute(t.Context(), work, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"path":"` + filename + `"}`, ID: filename, Name: "file.read"}})
			if filename == "test.txt" {
				if !strings.Contains(read, "sample") {
					t.Fatal(read)
				}
			} else if !strings.Contains(read, "此版本不支持读取这类文档") {
				t.Fatal(filename, read)
			}
		}
	}
}

func TestLargeDraftWriteAndRecovery(t *testing.T) {
	files, err := fileexec.Open(t.TempDir(), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	r := New(nil, nil, nil, nil, nil, nil, WithWorkspaceFiles(files))
	work := workdata.Work{Submission: workdata.Submission{Kind: "chat", SessionID: "session", ID: "work"}}
	const path = "workspace/skins/tea/icons.json"
	const size = 128 << 10
	content := `{"alarm":"` + strings.Repeat("<", size-12) + `"}`
	args, _ := json.Marshal(map[string]string{"path": path, "content": content})
	if len(args) <= rttool.MaxToolArguments || len(content) != size {
		t.Fatal(len(args), len(content))
	}
	call := rttool.Call{ToolCall: llm.ToolCall{Name: "file.write", ID: "large", Arguments: string(args)}, Step: 1}
	out := r.Execute(t.Context(), work, call)
	if !strings.HasPrefix(out, "Wrote ") {
		t.Fatal(out)
	}
	if receipt, ok, err := r.RecoverInterruptedEffect(t.Context(), work, call); err != nil || !ok || receipt != out {
		t.Fatal(ok, err, receipt)
	}
	read := rttool.Call{ToolCall: llm.ToolCall{Name: "file.read", ID: "read", Arguments: `{"path":"` + path + `"}`}, Step: 2}
	if got := r.Execute(t.Context(), work, read); got != content {
		t.Fatal("readback", len(got))
	}
	call.ID = "oversize"
	args, _ = json.Marshal(map[string]string{"path": path, "content": content + "x"})
	call.Arguments = string(args)
	if got := r.Execute(t.Context(), work, call); !strings.Contains(got, "invalid content") {
		t.Fatal(got)
	}
}
