package assistant

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
	"github.com/dearsprout/sprout/internal/features/identity"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

type styleChildStore struct{ targetedInputFixture }

func (*styleChildStore) WorkByID(context.Context, string, string) (workdata.Work, error) {
	return workdata.Work{Submission: workdata.Submission{
		ID: "coordinator", Kind: "subagent", DelegationRecipientID: "chat", DelegationDepth: 1,
		Text: "PRIVATE父任务", InheritedContext: "PRIVATE会话",
	}}, nil
}

func TestChildStyleSurvivesResumeAndAdditionalInput(t *testing.T) {
	docs := identity.NewDocuments(t.TempDir())
	doc, err := docs.SavePersonaDocument(persona.UserDocument, "PRIVATE姓名\n## 风格偏好\n<!-- PRIVATE注释 -->\n文章用短句\n## 近况\nPRIVATE近况", "missing")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := docs.SavePersonaDocument(persona.MemoryDocument, "PRIVATE记忆", "missing"); err != nil {
		t.Fatal(err)
	}
	store := &styleChildStore{}
	w := traceWork("subagent")
	w.DelegationDepth, w.ParentID, w.DelegationRecipientID = 2, "coordinator", "coordinator"
	model := replies(llm.Assistant("完成"))
	r := roleRuntime(store, model)
	r.documents = docs
	initial, err := r.prepare(t.Context(), w)
	if err != nil {
		t.Fatal(err)
	}
	if len(initial.Messages) != 2 || initial.Messages[1].Text() != w.Text || initial.Messages[1].Quoted {
		t.Fatal("style context changed the assignment")
	}
	item := initial.Messages[0]
	if !item.Quoted || !item.Retain || item.TrustedInstruction || item.Text() != `{"style_preferences":"文章用短句"}` {
		t.Fatalf("unexpected style item: %+v", item)
	}
	if _, err := docs.SavePersonaDocument(persona.UserDocument, "## 风格偏好\nPRIVATE新偏好", doc.Version); err != nil {
		t.Fatal(err)
	}
	w.Resume = initial.view()
	store.arrived.Store(true)
	traceExecute(t, r, w, model, 1)
	req := model.Requests[0]
	var text strings.Builder
	for _, msg := range req.Messages {
		text.WriteString(msg.Text())
	}
	if strings.Contains(req.System+text.String(), "PRIVATE") || strings.Contains(req.System, "文章用短句") ||
		strings.Count(text.String(), "文章用短句") != 1 || !strings.Contains(text.String(), "Skip the reminder") {
		t.Fatalf("unexpected resumed input: %s", text.String())
	}
}

func TestChildOmitsUnavailableStylePreferences(t *testing.T) {
	for _, name := range []string{"missing", "empty", "unreadable", "browser", "public research"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			docs := identity.NewDocuments(dir)
			w := traceWork("subagent")
			switch name {
			case "unreadable":
				if err := os.Mkdir(filepath.Join(dir, "USER.md"), 0700); err != nil {
					t.Fatal(err)
				}
			case "empty", "browser", "public research":
				body := "PRIVATE姓名\n## 风格偏好\n<!-- 填写说明 -->\n"
				if name != "empty" {
					body += "插图用暖色"
					w.DelegationRole = workdata.DelegationBrowser
					if name == "public research" {
						w.DelegationRole = workdata.DelegationPublicResearch
					}
				}
				if _, err := docs.SavePersonaDocument(persona.UserDocument, body, "missing"); err != nil {
					t.Fatal(err)
				}
			}
			r := roleRuntime(&workStore{}, replies())
			r.documents = docs
			in, err := r.prepare(t.Context(), w)
			if err != nil || len(in.Messages) != 1 || in.Messages[0].Text() != w.Text || strings.Contains(in.System, "PRIVATE") || strings.Contains(in.System, "插图用暖色") {
				t.Fatalf("unexpected profile data for %s: %v", name, err)
			}
		})
	}
}
