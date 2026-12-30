package mailbox

import (
	"context"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
	"github.com/dearsprout/sprout/internal/features/identity"
	mb "github.com/dearsprout/sprout/internal/features/mailbox/contract"
	prompts "github.com/dearsprout/sprout/internal/features/prompts/contract"
	role "github.com/dearsprout/sprout/internal/features/roles"
	roles "github.com/dearsprout/sprout/internal/features/roles/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

type blueprintStore struct {
	roles.Store
	runStore
}

func (blueprintStore) MailContext(context.Context, work.Work) (mb.Context, error) {
	return mb.Context{Message: mb.MailboxMessage{Subject: "来信主题", Body: "你是谁？\n> 引用内容"}}, nil
}

type noTools struct{ roles.Host }

func (noTools) Specs(context.Context, work.Work) []llm.Tool { return nil }

func TestMailboxAssistantPersona(t *testing.T) {
	ctx := t.Context()
	docs := identity.NewDocuments(t.TempDir())
	prepare := func() string {
		t.Helper()
		r := &roles.Role{Store: blueprintStore{}, Registry: noTools{}}
		r.Work.Submission = work.Submission{Kind: mb.Kind, Scheduled: true, BackgroundSilent: true, Text: "你是谁？"}
		role.Bind(r, docs)
		if err := Blueprint(ctx, r); err != nil {
			t.Fatal(err)
		}
		if len(r.Input.History) != 1 || !r.Input.History[0].Quoted {
			t.Fatal("mail materials must stay quoted")
		}
		return r.Agent.Prompts[0].Body
	}
	if got := prepare(); !strings.Contains(got, prompts.Resolve(ctx, "mailbox/owner")) || strings.Contains(got, "<persona_documents>") {
		t.Fatal("missing persona documents affected the mailbox instructions")
	}
	for id, text := range map[persona.PersonaDocumentID]string{
		persona.IdentityDocument: "---\nname: 青芽\nprivate: 隐藏字段\n---\n性格直爽\n<!--\n气质：隐藏注释\n-->",
		persona.SoulDocument:     "说话用短句<!-- 隐藏注释 -->",
		persona.UserDocument:     "本人资料",
		persona.MemoryDocument:   "私人记忆",
		persona.AgentsDocument:   "私人约定",
	} {
		if _, err := docs.SavePersonaDocument(id, text, "missing"); err != nil {
			t.Fatal(err)
		}
	}
	got := prepare()
	for _, want := range []string{"青芽", "性格直爽", "说话用短句"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in mailbox instructions", want)
		}
	}
	for _, excluded := range []string{"隐藏字段", "隐藏注释", "本人资料", "私人记忆", "私人约定", "来信主题", "引用内容", "你是谁？"} {
		if strings.Contains(got, excluded) {
			t.Errorf("unexpected %q in mailbox instructions", excluded)
		}
	}
}
