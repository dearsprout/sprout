package bootstrap

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/extensions"
	fileexec "github.com/dearsprout/sprout/internal/adapters/exec/files"
	skillfiles "github.com/dearsprout/sprout/internal/adapters/exec/resources"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/capabilities/skill"
	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	processtools "github.com/dearsprout/sprout/internal/features/process/tools"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/registry"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/record"
)

func TestDelegatedSkinDesign(t *testing.T) {
	for _, kind := range []chat.SessionKind{chat.SessionChat, chat.SessionSideChat} {
		t.Run(string(kind), func(t *testing.T) {
			f := newSkinFixture(t)
			f.start()
			ctx := t.Context()
			session, err := f.db.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			if kind == chat.SessionSideChat {
				session, err = f.db.CreateSession(ctx, chat.SessionInput{Kind: kind, Mode: chat.SessionFork, SourceSessionID: session.ID, Title: "皮肤设计"})
				sqltest.Require(t, err)
			}
			main, err := f.db.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "制作皮肤"})
			sqltest.Require(t, err)
			main = sqltest.ClaimDelegationFixture(t, f.db, ctx, main.ID)
			spawn := func(parent workdata.Work) workdata.Work {
				t.Helper()
				child, err := sqltest.SubmitDelegation(f.db, ctx, parent, workdata.Submission{ID: record.NewID(), ParentID: parent.ID, SessionID: session.ID, Kind: "subagent", Text: "制作皮肤", DelegationTitle: "制作皮肤"})
				sqltest.Require(t, err)
				return sqltest.ClaimDelegationFixture(t, f.db, ctx, child.ID)
			}
			child := spawn(main)
			items, err := registry.ManagedSkills(skillfiles.Reader{}, sqltest.BundledSkillsDir(t), "")
			sqltest.Require(t, err)
			files, err := fileexec.Open(f.files, t.TempDir(), nil)
			sqltest.Require(t, err)
			defer files.Close()
			// General delegates can request commands independently of skin tools.
			reg := tools.New(f.db, skill.NewCatalog(items, f.db), nil, nil, nil, nil, tools.WithSkins(f.service), tools.WithWorkspaceFiles(files), tools.WithProcessControls(struct{ processtools.ProcessControls }{}))
			var names []string
			var commands bool
			for _, group := range reg.Namespaces(ctx, child) {
				if group.Name == "skin" {
					names = group.Tools
				}
				if group.Name == "process" {
					commands = slices.Contains(group.Tools, "process.exec")
				}
			}
			if !slices.Equal(names, []string{"skin.list", "skin.save"}) {
				t.Fatal("wrong skin group", names, child.SessionKind)
			}
			invoke := func(w workdata.Work, name string, args any) string {
				t.Helper()
				raw, err := json.Marshal(args)
				sqltest.Require(t, err)
				call := tool.Call{Step: 1, ToolCall: llm.ToolCall{ID: record.NewID(), Name: name, Arguments: string(raw)}}
				if _, needs, err := reg.ApprovalFor(ctx, w, 1, call); err != nil || needs {
					t.Fatal(name, needs, err)
				}
				return sqltest.Invoke(reg, ctx, w, call)
			}
			if got := invoke(child, "tool.load", map[string][]string{"paths": {"skin", "skill", "file"}}); !strings.Contains(got, "skin.save") || strings.Contains(got, `"name":"skin.set"`) {
				t.Fatal(got)
			}
			if got := invoke(child, "skill.open", map[string]string{"id": "sprout-skin-design"}); !strings.Contains(got, "manifest.json") {
				t.Fatal(got)
			}
			if got := invoke(child, "skin.list", map[string]string{}); !strings.Contains(got, "classic") {
				t.Fatal(got)
			}
			const dir = "workspace/skins/tea/"
			var schema struct {
				Properties struct {
					Icons struct{ PropertyNames struct{ Enum []string } }
				}
			}
			sqltest.Require(t, json.Unmarshal(extensions.SkinSchema, &schema))
			icons := map[string]string{}
			for _, key := range schema.Properties.Icons.PropertyNames.Enum {
				icons[key] = `<svg viewBox="0 0 24 24"><!--` + strings.Repeat("x", 670) + `--><circle cx="12" cy="12" r="8"/></svg>`
			}
			raw, err := json.Marshal(icons)
			sqltest.Require(t, err)
			if len(raw) < 100<<10 || len(raw) > 128<<10 {
				t.Fatal("unexpected draft size", len(raw))
			}
			for path, content := range map[string]string{"manifest.json": skinManifest("tea", "初稿"), "icons.json": string(raw)} {
				if got := invoke(child, "file.write", map[string]string{"path": dir + path, "content": content}); !strings.HasPrefix(got, "Wrote ") {
					t.Fatal(got)
				}
			}
			if got := invoke(child, "file.read", map[string]string{"path": dir + "icons.json"}); got != string(raw) {
				t.Fatal("draft read", len(got))
			}
			invoke(child, "file.read", map[string]string{"path": dir + "manifest.json"})
			if got := invoke(child, "file.edit", map[string]string{"path": dir + "manifest.json", "old_text": "初稿", "new_text": "茶"}); !strings.Contains(got, "Replaced") {
				t.Fatal(got)
			}
			args := map[string]string{"skin_id": "tea"}
			if got := invoke(child, "skin.save", args); !strings.Contains(got, `"installed":"tea"`) || !strings.Contains(got, "duplicate_icons") {
				t.Fatal(got)
			}
			view := f.list()
			if len(view.Skins) != 2 || len(view.Skins[1].Icons) != 136 || view.Skins[1].Name != "茶" || view.Selection.SkinID != "classic" {
				t.Fatal("incomplete installation")
			}
			data, err := os.ReadFile(filepath.Join(f.home, "extensions/skins/tea/icons/tab.chat.svg"))
			if err != nil || string(data) != icons["tab.chat"] {
				t.Fatal(err)
			}
			denied := func(w workdata.Work, name string, args any) {
				t.Helper()
				if got := invoke(w, name, args); !strings.Contains(got, "unavailable") {
					t.Fatal("unexpected access", name, got)
				}
			}
			if !commands {
				t.Fatal("general delegate missing process.exec")
			}
			denied(child, "skin.set", args)
			second := spawn(child)
			scheduled, silent, special, other := child, child, child, child
			scheduled.Scheduled = true
			silent.BackgroundSilent = true
			special.DelegationRole = workdata.DelegationBrowser
			other.SessionKind = chat.SessionApp
			for _, w := range []workdata.Work{second, scheduled, silent, special, other} {
				for _, spec := range reg.DeferredSpecs(ctx, w, []string{"skin", "process"}) {
					if strings.HasPrefix(spec.Name, "skin.") || spec.Name == "process.exec" && w.ID != second.ID {
						t.Fatal("scope leak", spec.Name)
					}
				}
				denied(w, "skin.save", args)
				denied(w, "skin.list", map[string]string{})
			}
			cards, err := f.db.ActiveApprovals(ctx, session.ID)
			if err != nil || len(cards.Pending) != 0 || f.list().Revision != view.Revision {
				t.Fatal("unexpected approval or mutation", err)
			}
		})
	}
}
