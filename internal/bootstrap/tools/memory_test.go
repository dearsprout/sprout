package tools

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	fileexec "github.com/dearsprout/sprout/internal/adapters/exec/files"
	"github.com/dearsprout/sprout/internal/features/identity"
	"github.com/dearsprout/sprout/internal/features/tool/discovery"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

func TestMemoryNamespaceInventory(t *testing.T) {
	docs := identity.NewDocuments(t.TempDir())
	files, err := fileexec.Open(docs.AssistantHome(), t.TempDir(), docs)
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	r := New(nil, nil, publicSearchRetriever{}, docs, &groupedBrowser{}, nil, WithWorkspaceFiles(files))
	w := workdata.Work{Submission: workdata.Submission{Kind: "chat", DeviceBinding: workdata.DeviceBinding{InstallationID: "device"}}}
	groups := r.Namespaces(t.Context(), w)
	data, _ := json.Marshal(groups)
	t.Log(string(data))
	var first []string
	for _, s := range r.DeferredSpecs(t.Context(), w, nil) {
		first = append(first, s.Name)
	}
	slices.Sort(first)
	if !slices.Equal(first, []string{"file.apply_patch", "file.edit", "file.read", "file.write", "memory.get", "memory.search", "skill.open", "skill.read", "tool.exec", discovery.LoadToolNamespace}) {
		t.Errorf("initial %v", first)
	}
	seen := map[string]bool{}
	for _, g := range groups {
		for _, name := range g.Tools {
			if seen[name] || r.Entries.Get(name).Namespace() != g.Name {
				t.Errorf("bad group %s: %s", g.Name, name)
			}
			seen[name] = true
		}
	}
	for _, n := range []string{"file.read", "file.write", "file.edit", "artifact.write"} {
		if !seen[n] || r.Entries.Get(n).Namespace() != strings.SplitN(n, ".", 2)[0] {
			t.Error(n)
		}
	}
}

func TestBackgroundCanReadButCannotChangePersonaOrJournal(t *testing.T) {
	docs := identity.NewDocuments(t.TempDir())
	if err := docs.EnsurePersona(t.Context()); err != nil {
		t.Fatal(err)
	}
	files, err := fileexec.Open(docs.AssistantHome(), t.TempDir(), docs)
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	r := New(nil, nil, nil, docs, nil, nil, WithWorkspaceFiles(files))
	for _, w := range []workdata.Submission{{Kind: "subagent"}, {Kind: "feed"}, {Kind: "chat", Scheduled: true}, {Kind: "chat", BackgroundSilent: true}, {Kind: "chat", DelegationContinuation: true}, {Kind: "chat", DeviceBinding: workdata.DeviceBinding{VoiceCallID: "call"}, DelegationContinuation: true}} {
		w.SessionID = "s"
		w.ID = "background"
		run := func(name, args string) string {
			return r.Execute(t.Context(), workdata.Work{Submission: w}, rttool.Call{ToolCall: llm.ToolCall{Name: name, ID: name, Arguments: args}, Step: 1})
		}
		if got := run("file.read", `{"path":"USER.md"}`); !strings.Contains(got, "用户资料") {
			t.Fatal(w.Kind, got)
		}
		if got := run("file.read", `{"path":"./agents.md"}`); !strings.Contains(got, "工作约定") {
			t.Fatal(w.Kind, got)
		}
		for _, path := range []string{docs.AssistantHome() + "/uSeR.mD", "./User.MD", "./Agents.MD", "memory.md", "SOUL.md", "IDENTITY.md", "memory/2026-12-16.md"} {
			for _, name := range []string{"file.write", "file.edit"} {
				args := map[string]string{"path": path}
				if name == "file.edit" {
					args["old_text"] = "original"
					args["new_text"] = "bad"
				} else {
					args["content"] = "bad"
					args["mode"] = "append"
				}
				raw, _ := json.Marshal(args)
				if got := run(name, string(raw)); !strings.Contains(got, "not accessible") {
					t.Fatalf("%s %s %s: %s", w.Kind, name, path, got)
				}
			}
		}
	}
}
