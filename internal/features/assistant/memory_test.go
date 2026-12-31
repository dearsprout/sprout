package assistant

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	fileexec "github.com/dearsprout/sprout/internal/adapters/exec/files"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
	"github.com/dearsprout/sprout/internal/features/identity"
	"github.com/dearsprout/sprout/internal/features/memory"
	"github.com/dearsprout/sprout/internal/features/tool/discovery"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

func TestChatWritesMemoryWithoutDiscoveryAndReportsSoul(t *testing.T) {
	home := t.TempDir()
	docs := identity.NewDocuments(home)
	if err := docs.EnsurePersona(t.Context()); err != nil {
		t.Fatal(err)
	}
	files, err := fileexec.Open(home, t.TempDir(), docs)
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	s := &workStore{}
	m := replies(
		llm.Assistant("", llm.ToolCall{ID: "read1", Name: "file.read", Arguments: `{"path":"USER.md"}`}),
		llm.Assistant("", llm.ToolCall{ID: "write1", Name: "file.write", Arguments: `{"path":"USER.md","content":"用户本人喜欢蓝色"}`}),
		llm.Assistant("", llm.ToolCall{ID: "read-soul", Name: "file.read", Arguments: `{"path":"SOUL.md"}`}),
		llm.Assistant("", llm.ToolCall{ID: "edit1", Name: "file.edit", Arguments: `{"path":"` + home + `/soul.MD","old_text":"交流原则","new_text":"简洁"}`}),
		llm.Assistant("", llm.ToolCall{ID: "read2", Name: "file.read", Arguments: `{"path":"AGENTS.md"}`}),
		llm.Assistant("", llm.ToolCall{ID: "edit2", Name: "file.edit", Arguments: `{"path":"agents.MD","old_text":"## 工作方法","new_text":"## 工作方法\n- 导出后核对行数"}`}),
		llm.Assistant("已保存。"))
	r := fixtureRuntime(s, m, nil, docs, toolspkg.New(s, nil, nil, docs, nil, nil, toolspkg.WithWorkspaceFiles(files)), testAuthorizer(s))
	traceExecute(t, r, traceWork("chat"), m, 7)
	var first []string
	for _, spec := range m.Requests[0].Tools {
		first = append(first, spec.Name)
	}
	if !slices.Equal(first, []string{"artifact.present", "file.apply_patch", "file.edit", "file.read", "file.write", "memory.get", "memory.search", "skill.open", "skill.read", "tool.exec", discovery.LoadToolNamespace}) ||
		!strings.Contains(m.Requests[0].System, "media.generate_speech") ||
		!strings.Contains(m.Requests[0].System, "当场维护记忆") {
		t.Fatalf("tools %v", first)
	}
	if !strings.Contains(s.result, "SOUL.md") {
		t.Fatal(s.result, s.failure)
	}
	_, notes, err := docs.ReadPersona()
	if err != nil || notes.User != "用户本人喜欢蓝色" || !strings.Contains(notes.Soul, "# 简洁") || !strings.Contains(notes.Agents, "导出后核对行数") {
		t.Fatal(notes, err)
	}
}

func TestMemoryObservationHasNoToolOrChatOutput(t *testing.T) {
	const answer = `{"facts":[],"changes":[]}`
	s := &workStore{}
	m := replies(llm.Assistant(answer))
	r := roleRuntime(s, m)
	a := r.definition(t.Context(), traceWork("chat"))
	r.SetAgents(func() Registry { return Registry{"memory": {Agent: a}} })
	got, err := memory.Observe(r.ObserveCurrent).Propose(t.Context(), `{"mode":"review","messages":[]}`)
	if err != nil || got != answer || len(m.Requests) != 1 || len(m.Requests[0].Tools) != 0 ||
		!strings.Contains(m.Requests[0].System, "静默维护") || s.result != "" {
		t.Fatalf("observation got %q, error %v, requests %d", got, err, len(m.Requests))
	}
}

func TestMemoryToolsFindDailyLogsAndSeparateSessionMessages(t *testing.T) {
	home := t.TempDir()
	docs := identity.NewDocuments(home)
	if _, err := docs.SavePersonaDocument(persona.UserDocument, "速览里的配色", "missing"); err != nil {
		t.Fatal(err)
	}
	if _, err := docs.SavePersonaDocument(persona.AgentsDocument, "导出前核对配色", "missing"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(home, "memory"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "memory", "2026-12-16.md"), []byte("历史配色\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s := &workStore{}
	m := replies(
		llm.Assistant("", llm.ToolCall{ID: "find", Name: "memory.search", Arguments: `{"query":"配色"}`}),
		llm.Assistant("", llm.ToolCall{ID: "fetch", Name: "memory.get", Arguments: `{"id":"file:memory/2026-12-16.md:1"}`}),
		llm.Assistant("", llm.ToolCall{ID: "convention", Name: "memory.get", Arguments: `{"id":"file:AGENTS.md:1"}`}),
		llm.Assistant("done"))
	r := fixtureRuntime(s, m, nil, docs, toolspkg.New(s, nil, nil, docs, nil, nil), testAuthorizer(s))
	traceExecute(t, r, traceWork("chat"), m, 4)
	for i, terms := range map[int][]string{1: {"files", "messages", "速览里的配色", "file:AGENTS.md:1", "file:memory/2026-12-16.md:1"}, 2: {"历史配色"}, 3: {"导出前核对配色"}} {
		messages := m.Requests[i].Messages
		points := m.Requests[i].CacheBreakpoints
		if len(points) != 1 || points[0] != len(messages)-2 || messages[len(messages)-1].Text() != "用户时区未知" {
			t.Fatal("clock must follow the history cache boundary")
		}
		last := messages[points[0]].Text()
		for _, term := range terms {
			if !strings.Contains(last, term) {
				t.Fatal(i, last)
			}
		}
	}
}
