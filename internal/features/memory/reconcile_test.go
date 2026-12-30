package memory

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
	"github.com/dearsprout/sprout/internal/features/identity"
	memorydata "github.com/dearsprout/sprout/internal/features/memory/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

func TestNightlyMemoryAcceptsBuiltinProposalExample(t *testing.T) {
	var example string
	for line := range strings.SplitSeq(promptdata.Block("memory/maintain"), "\n") {
		if strings.HasPrefix(line, "{") {
			example = line
			break
		}
	}
	if example == "" {
		t.Fatal("missing JSON example in memory/maintain")
	}
	d := newTestFiles(t.TempDir())
	if _, err := d.SavePersonaDocument(persona.MemoryDocument, "## 事实\n原行全文\n", "missing"); err != nil {
		t.Fatal(err)
	}
	day := time.Now()
	msgs := []memorydata.MemoryMessage{
		{Seq: 12, Role: "user", At: day, Text: "旧记录"},
		{Seq: 15, Role: "user", At: day, Text: "忘掉旧记录"},
		{Seq: 16, Role: "assistant", At: day, Text: "已删除"},
		{Seq: 18, Role: "user", At: day, Text: "新行全文"},
	}
	r, err := d.Maintain(t.Context(), Nightly, day, msgs, func(context.Context, string) (string, error) { return example, nil })
	if err != nil || r.Rejected != 0 || r.Facts != 1 || r.Changes != 1 || !slices.Equal(r.DeleteOnly, []int64{12, 15, 16}) {
		t.Fatal(r, err)
	}
	doc, err := d.ReadPersonaDocument(persona.MemoryDocument)
	if err != nil || doc.Markdown != "## 事实\n新行全文\n" {
		t.Fatal(doc.Markdown, err)
	}
}

func TestMaintainMemoryLineCASNoopAndInvalidProposal(t *testing.T) {
	home := t.TempDir()
	docs := newTestFiles(home)
	original := "标题\r\n原文\r\n其他内容\r\n"
	before, err := docs.SavePersonaDocument(persona.MemoryDocument, original, "missing")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := docs.SavePersonaDocument(persona.SoulDocument, "原有语气", "missing"); err != nil {
		t.Fatal(err)
	}
	if _, err := docs.SavePersonaDocument(persona.UserDocument, "原有用户", "missing"); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	msgs := []memorydata.MemoryMessage{{Seq: 2, At: now, Role: "user", Text: "更新"}}
	run := func(plan string, edit bool) (memorydata.MemoryResult, error) {
		return docs.Maintain(t.Context(), Nightly, now, msgs, func(context.Context, string) (string, error) {
			if edit {
				if _, err := docs.SavePersonaDocument(persona.MemoryDocument, "用户同时修改", before.Version); err != nil {
					t.Fatal(err)
				}
			}
			return plan, nil
		})
	}
	plan := `{"facts":[],"changes":[{"source":2,"file":"MEMORY.md","line":2,"before":"原文","after":"新内容"}]}`
	for _, bad := range []string{
		strings.Replace(plan, "MEMORY.md", "SOUL.md", 1),
		strings.Replace(plan, "MEMORY.md", "AGENTS.md", 1),
		strings.Replace(plan, "原文", "过时原文", 1),
		strings.ReplaceAll(plan, "source\":2", "source\":3"),
		strings.Replace(plan, "新内容", `新\n内容`, 1),
		strings.Replace(plan, `,"after":"新内容"`, "", 1),
	} {
		if r, err := run(bad, false); err != nil || r.Rejected != 1 || r.Changes != 0 {
			t.Fatal("bad proposal admitted", err)
		}
	}
	if r, err := run(`{"facts":[],"changes":[]}`, false); err != nil || r.Rejected != 0 {
		t.Fatal(err)
	}
	current, err := docs.ReadPersonaDocument(persona.MemoryDocument)
	if err != nil || current.Version != before.Version {
		t.Fatal(err, current.Version)
	}
	if _, err := run(plan, true); !errors.Is(err, persona.ErrPersonaDocumentChanged) {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "memory")); !os.IsNotExist(err) {
		t.Fatal("failed attempt created a journal")
	}
	_, notes, err := docs.ReadPersona()
	if err != nil || notes.Memory != "用户同时修改" || notes.Soul != "原有语气" || notes.User != "原有用户" {
		t.Fatal(notes, err)
	}
}

func TestJournalAppendAndDemoteWithoutLosingUnrelatedLines(t *testing.T) {
	home := t.TempDir()
	docs := newTestFiles(home)
	now := time.Now()
	if _, err := docs.SavePersonaDocument(persona.MemoryDocument, "标题\r\n旧内容\r\n末行", "missing"); err != nil {
		t.Fatal(err)
	}
	msgs := []memorydata.MemoryMessage{{Seq: 4, At: now}, {Seq: 5, At: now.Add(time.Minute)}}
	plan := `{"facts":[{"source":5,"text":"最后"},{"source":4,"text":"先前"}],"changes":[{"source":5,"file":"MEMORY.md","line":2,"before":"旧内容","after":"新内容"}]}`
	apply := func() error {
		_, err := docs.Maintain(t.Context(), Nightly, now, msgs, func(context.Context, string) (string, error) { return plan, nil })
		return err
	}
	if err := apply(); err != nil {
		t.Fatal(err)
	}
	current, err := docs.ReadPersonaDocument(persona.MemoryDocument)
	if err != nil || current.Markdown != "标题\r\n新内容\r\n末行" {
		t.Fatal(err, current.Markdown)
	}
	plan = `{"facts":[{"source":5,"text":"最后"}],"changes":[]}`
	if err := apply(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(home, "memory", now.Format(time.DateOnly)+".md"))
	text := string(raw)
	if err != nil || !strings.Contains(text, "旧内容") || strings.Index(text, "先前") > strings.Index(text, "最后") || strings.Count(text, "最后") != 1 {
		t.Fatal(err, text)
	}
	for _, id := range []string{"file:memory/../../secret:1", "file:SOUL.md:1", "file:memory/2024-02-31.md:1", "file:USER.md:0"} {
		if _, err := docs.MemoryLine(id); err == nil {
			t.Fatal(id)
		}
	}
}

func TestNightlyMemoryUsesExistingSectionsAndExcludesAgents(t *testing.T) {
	docs := newTestFiles(t.TempDir())
	if err := docs.EnsurePersona(t.Context()); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	msgs := []memorydata.MemoryMessage{{Seq: 1, Role: "user", At: now, Text: "我喜欢短答，养了一只猫。"}}
	apply := func(mode, plan string) (memorydata.MemoryResult, error) {
		return docs.Maintain(t.Context(), mode, now, msgs, func(_ context.Context, input string) (string, error) {
			if strings.Contains(input, "AGENTS.md") || strings.Contains(input, "# 工作约定") {
				t.Fatal("work conventions sent to memory maintenance")
			}
			return plan, nil
		})
	}
	for _, mode := range []string{Review, Nightly} {
		r, err := apply(mode, `{"facts":[],"changes":[{"file":"AGENTS.md","line":1,"before":"# 工作约定","after":"改写","source":1}]}`)
		if err != nil || r.Rejected != 1 || r.Changes != 0 {
			t.Fatal("accepted AGENTS edit", mode, err)
		}
	}
	plan := `{"facts":[],"changes":[
		{"file":"MEMORY.md","line":0,"section":"## 偏好","before":"","after":"- 喜欢短答","source":1},
		{"file":"MEMORY.md","line":0,"section":"## 事实","before":"","after":"- 养了一只猫","source":1}
	]}`
	if r, err := apply(Nightly, strings.Replace(plan, "## 事实", "## 未知", 1)); err != nil || r.Rejected != 1 || r.Changes != 1 {
		t.Fatal("accepted unknown section", err)
	}
	for range 2 {
		if r, err := apply(Nightly, plan); err != nil || r.Rejected != 0 {
			t.Fatal(err)
		}
	}
	doc, err := docs.ReadPersonaDocument(persona.MemoryDocument)
	if err != nil || doc.Markdown != "# 记忆\n\n## 承诺\n\n## 事实\n- 养了一只猫\n\n## 偏好\n- 喜欢短答\n" {
		t.Fatal(doc.Markdown, err)
	}
}

func TestJournalRejectsLinks(t *testing.T) {
	for _, kind := range []string{"parent", "symlink", "hardlink"} {
		t.Run(kind, func(t *testing.T) {
			home, other := t.TempDir(), t.TempDir()
			name := "2026-12-16.md"
			outside := filepath.Join(other, name)
			if err := os.WriteFile(outside, []byte("secret"), 0600); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(home, "memory")
			var err error
			if kind == "parent" {
				err = os.Symlink(other, dir)
			} else {
				if err = os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
				link := os.Symlink
				if kind == "hardlink" {
					link = os.Link
				}
				err = link(outside, filepath.Join(dir, name))
			}
			if err != nil {
				t.Fatal(err)
			}
			if got, err := newTestFiles(home).MemoryLine(fmt.Sprintf("file:memory/%s:1", name)); err == nil || got.Text != "" {
				t.Fatal(got, err)
			}
		})
	}
}

func TestMemoryRejectsOnlyBadRowsAndLogsSafeOriginalCoordinates(t *testing.T) {
	home := t.TempDir()
	d := newTestFiles(home)
	var logs bytes.Buffer
	ctx := telemetry.WithLogger(t.Context(), slog.New(slog.NewTextHandler(&logs, nil)))
	day := time.Now()
	msgs := []memorydata.MemoryMessage{{Seq: 2, At: day, Role: "user"}, {Seq: 5, At: day, Role: "user"}}
	_, err := d.SavePersonaDocument(persona.UserDocument, "原内容\n", "missing")
	if err != nil {
		t.Fatal(err)
	}
	plan := `{"facts":[{"source":5,"text":"保留"},{"source":999,"text":"PRIVATE"}],"changes":[
		{"source":5,"file":"USER.md","line":1,"before":"PRIVATE","after":"错误"},
		{"source":2,"file":"USER.md","line":"PRIVATE","before":"","after":"错误"},
		{"source":2,"file":"USER.md","line":1,"before":"原内容","after":"已更正"},
		{"source":2,"file":"USER.md","line":1,"before":"原内容","after":"重复"},
		{"source":2,"file":"MEMORY.md","line":0,"before":"","after":"PRIVATE\n换行"},
		{"source":2,"file":"MEMORY.md","line":0,"before":"","after":"保留"},
		{"PRIVATE":true}
	]}`
	r, err := d.Maintain(ctx, Nightly, day, msgs, func(context.Context, string) (string, error) { return plan, nil })
	if err != nil || r.Facts != 1 || r.Changes != 2 || r.Rejected != 6 {
		t.Fatal(r, err, logs.String())
	}
	_, notes, err := d.ReadPersona()
	if err != nil || notes.Memory != "保留\n" || notes.User != "已更正\n" {
		t.Fatal(notes, err)
	}
	for _, want := range []string{"entry=changes[0] field=before rule=original_line_mismatch", "entry=changes[1] field=line rule=wrong_json_type", "entry=changes[3] field=line rule=duplicate_edit", "entry=changes[4] field=after rule=must_be_single_line_without_nul", "entry=changes[6] field=object rule=unknown_field", "entry=facts[1] field=source rule=unknown_message"} {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("missing %q: %s", want, logs.String())
		}
	}
	for _, bad := range []string{`{"facts":null,"changes":[]}`, `{"facts":[],"changes":[]} PRIVATE`, `{"facts":[],"changes":[],"PRIVATE":1}`, strings.Repeat("PRIVATE", 10000)} {
		_, err = d.Maintain(ctx, Nightly, day, msgs, func(context.Context, string) (string, error) { return bad, nil })
		if !errors.Is(err, ErrMemoryProposal) || strings.Contains(err.Error(), "PRIVATE") {
			t.Fatal(err)
		}
	}
	if strings.Contains(logs.String(), "PRIVATE") || !strings.Contains(logs.String(), "field=facts rule=required_array") || !strings.Contains(logs.String(), "field=response rule=expected_single_json_value") {
		t.Fatal(logs.String())
	}
}

func TestMemoryOverBudgetEntryDoesNotBlockSmallerAdditions(t *testing.T) {
	d := newTestFiles(t.TempDir())
	initial := strings.Repeat("a", 4080) + "\n"
	if _, err := d.SavePersonaDocument(persona.UserDocument, initial, "missing"); err != nil {
		t.Fatal(err)
	}
	plan := `{"facts":[],"changes":[{"source":1,"file":"USER.md","line":0,"before":"","after":"A"},{"source":1,"file":"USER.md","line":0,"before":"","after":"this entry is too long"},{"source":1,"file":"USER.md","line":0,"before":"","after":"B"}]}`
	r, err := d.Maintain(t.Context(), Nightly, time.Now(), []memorydata.MemoryMessage{{Seq: 1}}, func(context.Context, string) (string, error) { return plan, nil })
	if err != nil || r.Changes != 2 || r.Rejected != 1 {
		t.Fatal(r, err)
	}
	got, err := d.ReadPersonaDocument(persona.UserDocument)
	if err != nil || got.Markdown != initial+"A\nB\n" {
		t.Fatal("rollback lost accepted entries", err)
	}
}

func TestForgetRemovesWithoutArchivingOrReintroducingTheTurn(t *testing.T) {
	for _, mode := range []string{Review, Nightly} {
		t.Run(mode, func(t *testing.T) {
			home := t.TempDir()
			d := newTestFiles(home)
			for _, key := range []persona.PersonaDocumentID{persona.UserDocument, persona.MemoryDocument} {
				if _, err := d.SavePersonaDocument(key, "保留\n旧记录\n删除备注\n", "missing"); err != nil {
					t.Fatal(err)
				}
			}
			day := time.Now()
			msgs := []memorydata.MemoryMessage{
				{Seq: 1, Session: "a", Role: "user", At: day, Text: "旧记录"},
				{Seq: 2, Session: "a", Role: "user", At: day, Text: "请删掉旧记录"},
				{Seq: 3, Session: "b", Role: "user", At: day, Text: "无关内容"},
				{Seq: 4, Session: "a", Role: "assistant", At: day, Text: "已删除"},
			}
			plan := `{"forget":[1,2],"facts":[{"source":1,"text":"旧记录"},{"source":2,"text":"删除请求"},{"source":4,"text":"删除备注"}],"changes":[
				{"source":1,"file":"USER.md","line":0,"before":"","after":"旧记录"},
				{"source":2,"file":"MEMORY.md","line":2,"before":"旧记录","after":""},
				{"source":2,"file":"USER.md","line":2,"before":"旧记录","after":""},
				{"source":2,"file":"USER.md","line":3,"before":"删除备注","after":""},
				{"source":2,"file":"MEMORY.md","line":3,"before":"删除备注","after":""},
				{"source":4,"file":"MEMORY.md","line":1,"before":"保留","after":"删除备注"},
				{"source":4,"file":"MEMORY.md","line":0,"before":"","after":"删除提醒"}
			]}`
			r, err := d.Maintain(t.Context(), mode, day, msgs, func(context.Context, string) (string, error) { return plan, nil })
			if err != nil || r.Facts != 0 || r.Changes != 4 || r.Rejected != 6 || !slices.Equal(r.DeleteOnly, []int64{1, 2, 4}) {
				t.Fatal(r, err)
			}
			_, notes, err := d.ReadPersona()
			if err != nil || notes.User != "保留\n" || notes.Memory != "保留\n" {
				t.Fatal(notes, err)
			}
			if _, err = os.Stat(filepath.Join(home, "memory")); !os.IsNotExist(err) {
				t.Fatal("deletion created a journal", err)
			}
		})
	}
}

func TestForgetWithoutRemainingEntries(t *testing.T) {
	for _, test := range []struct{ name, extra, changes, want string }{
		{"ordinary deletion cannot blank document", "", `{"source":1,"file":"USER.md","line":1,"before":"唯一记录","after":""}`, "唯一记录"},
		{"explicit forget may remove the sole fact", `"forget":[1],`, `{"source":1,"file":"USER.md","line":1,"before":"唯一记录","after":""}`, ""},
		{"already removed", `"forget":[1],`, `{"source":1,"file":"MEMORY.md","line":0,"before":"","after":"删除备注"}`, "唯一记录"},
	} {
		t.Run(test.name, func(t *testing.T) {
			home := t.TempDir()
			d := newTestFiles(home)
			if _, err := d.SavePersonaDocument(persona.UserDocument, "唯一记录", "missing"); err != nil {
				t.Fatal(err)
			}
			plan := "{" + test.extra + `"facts":[],"changes":[` + test.changes + `]}`
			msgs := []memorydata.MemoryMessage{{Seq: 1, Role: "user", Text: "请忘掉这件事"}}
			r, err := d.Maintain(t.Context(), Nightly, time.Now(), msgs, func(context.Context, string) (string, error) { return plan, nil })
			if err != nil {
				t.Fatal(err)
			}
			_, notes, err := d.ReadPersona()
			if err != nil || notes.Memory != "" || notes.User != test.want || (test.extra != "" && len(r.DeleteOnly) != 1) {
				t.Fatal(r, notes, err)
			}
			if _, err = os.Stat(filepath.Join(home, "memory")); !os.IsNotExist(err) {
				t.Fatal("unexpected journal", err)
			}
		})
	}
}

func TestMemoryHitHasAbsolutePathAndStableID(t *testing.T) {
	home := t.TempDir()
	d := newTestFiles(home)
	if err := d.EnsurePersona(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "memory"), 0700); err != nil {
		t.Fatal(err)
	}
	const marker = "synthetic-search-246"
	for _, name := range []string{"MEMORY.md", "memory/2026-12-26.md"} {
		if err := os.WriteFile(filepath.Join(home, name), []byte(marker), 0600); err != nil {
			t.Fatal(err)
		}
	}
	hits, err := d.SearchMemory(t.Context(), marker)
	if err != nil || len(hits) != 2 {
		t.Fatal(hits, err)
	}
	for i, name := range []string{"MEMORY.md", "memory/2026-12-26.md"} {
		id := "file:" + name + ":1"
		hit, err := d.MemoryLine(id)
		if err != nil || hit != hits[i] || hit.Path != filepath.Join(home, name) || hit.ID != id {
			t.Fatal(hit, hits[i], err)
		}
	}
}

type testFiles struct {
	*Files
	*identity.Documents
}

func newTestFiles(home string) testFiles {
	docs := identity.NewDocuments(home)
	return testFiles{NewFiles(docs), docs}
}
