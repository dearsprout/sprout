package tools_test

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	fileexec "github.com/dearsprout/sprout/internal/adapters/exec/files"
	"github.com/dearsprout/sprout/internal/bootstrap/roles"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/capabilities/web"
	artifactstools "github.com/dearsprout/sprout/internal/features/artifacts/tools"
	browserdata "github.com/dearsprout/sprout/internal/features/browser/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	connectorstools "github.com/dearsprout/sprout/internal/features/connectors/tools"
	"github.com/dearsprout/sprout/internal/features/identity"
	processtools "github.com/dearsprout/sprout/internal/features/process/tools"
	"github.com/dearsprout/sprout/internal/features/tool/discovery"
	voice "github.com/dearsprout/sprout/internal/features/voice/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
)

// Enable optional registrations without contacting providers or dispatching any actions.
type voiceToolPorts struct {
	connectorstools.Connectors
	artifactstools.ImageGenerator
	artifactstools.VideoGenerator
	processtools.ProcessControls
}

func TestVoiceChoicesRequireTheUsersWords(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	call := voice.Session{SessionID: session.ID, CallID: "call"}
	const spoken = "以后你叫芽芽"
	sqltest.Require(t, s.BeginVoiceTranscript(ctx, call, voice.Context{}))
	sqltest.Require(t, s.ApplyVoiceTranscript(ctx, call, voice.Event{Type: "user.final", ItemID: "turn", Text: spoken}))
	id, err := s.SubmitVoiceTask(ctx, call, "handoff", "turn", "把助理名字改成花花")
	sqltest.Require(t, err)
	sqltest.Require(t, s.EndVoiceTranscript(ctx, call))
	w := sqltest.ClaimDelegationFixture(t, s, ctx, id)
	if w.ApprovalSubject().Purpose != spoken || w.Text == spoken {
		t.Fatal("review must use the transcript independently of the task brief")
	}
	r := tools.New(s, nil, nil, identity.NewDocuments(t.TempDir()), nil, nil)
	update := func(name string) string {
		return r.Execute(ctx, w, rttool.Call{ToolCall: llm.ToolCall{
			ID: name, Name: "onboarding.update_identity", Arguments: `{"name":"` + name + `"}`,
		}})
	}
	if got := update("花花"); !strings.Contains(got, "exact choice") {
		t.Fatal("accepted choice from the brief", got)
	}
	if got := update("芽芽"); !strings.Contains(got, `"name":"芽芽"`) {
		t.Fatal("rejected spoken choice", got)
	}
}

type voiceBrowser struct{ browserdata.Browser }

func (voiceToolPorts) VideoAvailable(context.Context) bool  { return true }
func (voiceToolPorts) ImageProtocol(context.Context) string { return "image_generation" }
func (voiceBrowser) Available() bool                        { return true }
func (voiceToolPorts) Callable() bool                       { return true }

func TestVoiceSendResumesBuildAndReplaysReceipt(t *testing.T) {
	s, ctx := sqltest.Database(t)
	main, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	call := voice.Session{SessionID: main.ID, CallID: "voice-build"}
	sqltest.Require(t, s.BeginVoiceTranscript(ctx, call, voice.Context{}))
	const spoken = "继续刚才的日历"
	sqltest.Require(t, s.ApplyVoiceTranscript(ctx, call, voice.Event{Type: "user.final", ItemID: "turn", Text: spoken}))
	id, err := s.SubmitVoiceTask(ctx, call, "handoff", "turn", spoken)
	sqltest.Require(t, err)
	sqltest.Require(t, s.EndVoiceTranscript(ctx, call))
	w := sqltest.ClaimDelegationFixture(t, s, ctx, id)
	r := tools.New(s, nil, nil, identity.NewDocuments(t.TempDir()), nil, nil)
	build := rttool.Call{ToolCall: llm.ToolCall{ID: "create", Name: "app.build", Arguments: `{"title":"日历","kind":"static","request":"日历"}`}, Step: 1}
	var receipt struct {
		ID string `json:"build_id"`
	}
	raw := r.Execute(ctx, w, build)
	if json.Unmarshal([]byte(raw), &receipt) != nil || receipt.ID == "" {
		t.Fatal(raw)
	}
	sqltest.Require(t, s.CancelWork(ctx, receipt.ID))
	send := rttool.Call{ToolCall: llm.ToolCall{ID: "send", Name: "subagent.send", Arguments: `{"id":"` + receipt.ID + `","message":"继续刚才的日历"}`}, Step: 2}
	got := r.Execute(ctx, w, send)
	replay, found, err := r.RecoverInterruptedDelegation(ctx, w, send)
	if err != nil || !found || replay != got || !strings.Contains(got, `"resumed":true`) || !strings.Contains(got, receipt.ID) {
		t.Fatal(got, found, err)
	}
	send.ID = "append"
	if got := r.Execute(ctx, w, send); !strings.Contains(got, `"appended":true`) {
		t.Fatal(got)
	}
	send.ID, send.Arguments = "missing", `{"id":"missing","message":"继续"}`
	if got := r.Execute(ctx, w, send); !strings.Contains(got, `"accepted":false`) || !strings.Contains(got, "未执行") {
		t.Fatal(got)
	}
}

func TestVoiceChatToolParity(t *testing.T) {
	s, ctx := sqltest.Database(t)
	docs := identity.NewDocuments(t.TempDir())
	files, err := fileexec.Open(t.TempDir(), t.TempDir(), docs)
	sqltest.Require(t, err)
	defer files.Close()
	ports := voiceToolPorts{}
	search := web.SearchFunc(func(context.Context, web.Query) (web.Response, error) { panic("unexpected search") })
	r := tools.New(s, nil, search, docs, voiceBrowser{}, ports, tools.WithWorkspaceFiles(files),
		tools.WithProcessControls(ports),
		tools.WithImageGenerator(ports), tools.WithVideoGenerator(ports),
		tools.WithPublicReader(func(context.Context, string) (publicweb.Page, error) { panic("unexpected fetch") }))
	names := func(specs []llm.Tool) []string {
		var names []string
		for _, spec := range specs {
			names = append(names, spec.Name)
		}
		slices.Sort(names)
		return names
	}
	withoutTextOnly := func(specs []llm.Tool) []llm.Tool {
		return slices.DeleteFunc(specs, func(s llm.Tool) bool {
			return strings.HasPrefix(s.Name, "permission.") || s.Name == "chat.react" || s.Name == "sprout.get_config" || s.Name == "sprout.set_config" || s.Name == "sprout.restart"
		})
	}
	chat := workdata.Work{Submission: workdata.Submission{SessionID: "s", Kind: "chat"}}
	for _, kind := range []chatdata.SessionKind{chatdata.SessionChat, chatdata.SessionSideChat} {
		for _, device := range []string{"", "phone"} {
			chat.SessionKind, chat.InstallationID = kind, device
			voice := chat
			voice.VoiceCallID = "call"
			initial := names(r.DeferredSpecs(ctx, voice, nil))
			if !slices.Contains(initial, "process.exec") || !slices.Contains(initial, "connector.connect") || !slices.Contains(initial, "widget.create") || slices.Contains(initial, "process.poll") {
				t.Fatalf("unexpected initial tools %v", initial)
			}
			if !slices.Contains(initial, "alarm.create") {
				t.Fatal("missing resident iPhone alarm tool")
			}
			if roles.Key(voice) != roles.Key(chat) || !voice.InteractiveChat() || voice.ApprovalSubject() != chat.ApprovalSubject() {
				t.Errorf("different chat roles or approval subjects: %s vs %s", roles.Key(voice), roles.Key(chat))
			}
			if !reflect.DeepEqual(r.Specs(ctx, voice), withoutTextOnly(r.Specs(ctx, chat))) || strings.Contains(r.NamespaceGuidance(ctx, voice), "chat.react") || strings.Contains(r.NamespaceGuidance(ctx, voice), "permission.preapprove") {
				t.Errorf("different tool definitions or namespace guidance for %s/%s", kind, device)
			}
			groups := [][]string{nil}
			for _, ns := range r.Namespaces(ctx, chat) {
				groups = append(groups, []string{ns.Name})
			}
			for _, ns := range groups {
				if !reflect.DeepEqual(r.DeferredSpecs(ctx, voice, ns), withoutTextOnly(r.DeferredSpecs(ctx, chat, ns))) {
					t.Errorf("different schemas after loading %q for %s/%s", ns, kind, device)
				}
			}
		}
	}
	// A real timer has a narrower catalog than the other scheduled-model sources.
	scheduled := strings.Fields(`artifact.edit artifact.list artifact.read artifact.write browser.find
        browser.lookup_citation_url browser.open browser.search connector.invoke connector.list_commands
        connector.search cron.create cron.delete cron.get cron.list cron.pause cron.resume cron.run
        cron.update file.apply_patch file.edit file.read file.write followup.get followup.set goal.create
        goal.create_entry goal.get goal.list goal.search goal.set_status goal.update memory.get memory.search
        onboarding.update_identity skill.open skill.read subagent.close subagent.list subagent.send
        subagent.spawn tool.exec tool.load tracking.create tracking.create_entry tracking.get
        tracking.list tracking.search tracking.set_status tracking.update
        watcher.create watcher.delete watcher.disable watcher.dry_run watcher.enable watcher.get watcher.list watcher.list_runs watcher.update`)
	for _, sub := range []workdata.Submission{
		{Kind: "chat", Scheduled: true},
		{Kind: "chat", BackgroundSilent: true},
		{Kind: "chat", DelegationRecipientID: "private"},
	} {
		w := workdata.Work{Submission: sub}
		got := names(r.Specs(ctx, w))
		if sub.Scheduled && !slices.Equal(got, scheduled) {
			t.Errorf("scheduled catalog changed: %v", got)
		}
		if slices.Contains(got, "process.exec") || slices.Contains(got, "process.poll") || slices.Contains(got, "connector.connect") {
			t.Errorf("foreground tools in background: %v", got)
		}
		if roles.Key(w) != "scheduled" || w.InteractiveChat() || !slices.Equal(names(r.DeferredSpecs(ctx, w, nil)), []string{discovery.LoadToolNamespace}) {
			t.Fatal("unexpected scheduled role", sub)
		}
	}
}
