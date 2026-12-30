package contract

import (
	"context"
	"time"

	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	"github.com/dearsprout/sprout/internal/capabilities/skill"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rendered "github.com/dearsprout/sprout/internal/runtime/prompt"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

type Store interface {
	HistoryForWork(context.Context, workdata.Work, int) ([]chatdata.Message, error)
	WorkByID(context.Context, string, string) (workdata.Work, error)
	Finish(context.Context, workdata.Work, string, string) error
	FinishWithQuickReplies(context.Context, workdata.Work, string, []chatdata.QuickReplyOption) error
	ResetModelOutput(context.Context, workdata.Work) error
	Renew(context.Context, workdata.Work, time.Duration) error
	ModelStreamEvent(context.Context, workdata.Work, runagent.Event) error
}

type Authorizer interface {
	PrepareDispatch(context.Context, workdata.Work, permissions.Action, runagent.Checkpoint) (permissions.Authorization, error)
}

// Support binds the assistant services used by role declarations.
type Support interface {
	Persona(context.Context) (identitydata.Profile, identitydata.PersonaMarkdown)
	StylePreferences(context.Context) string
	PersonaGuidance(context.Context, identitydata.PersonaMarkdown) string
	SystemPrompt(context.Context, workdata.Work, []skill.Skill, time.Time, identitydata.Profile) string
	Mailboxes()
	Explore(context.Context, bool) error
	DeclareTools(context.Context, bool) error
	Failure(context.Context, error) error
}

type Blueprint func(context.Context, *Role) error

// Role supplies the work-scoped ports used while declaring an agent.
type Role struct {
	Paths         workspacefs.Paths
	Settled       bool
	ObserveText   func(context.Context, observation.Task) (string, error)
	ObserveImages func(context.Context, observation.Task) (string, error)
	Work          workdata.Work
	Store         Store
	Log           runagent.RunLog
	Support
	Registry   Host
	Skills     *skill.Catalog
	SkillNames []string
	Authorizer Authorizer
	Lease      time.Duration
	Discussion func(context.Context, workdata.Work) (string, []string, error)
	Allowed    func(context.Context, tool.Call) bool
	Agent      runagent.Agent
	Input      runagent.RunInput
	Sink       runagent.EventSink
}

func (r *Role) Static(body string) {
	r.Agent.Prompts = append([]rendered.Block{{Body: body}}, r.Agent.Prompts...)
}

func (r *Role) AssistantIdentity(ctx context.Context) string {
	if r.Support == nil {
		return ""
	}
	profile, notes := r.Persona(ctx)
	return "\n<identity_profile>\n" + string(identitydata.ProfileJSON(profile)) + "\n</identity_profile>\n" +
		r.PersonaGuidance(ctx, identitydata.PersonaMarkdown{Identity: notes.Identity, Soul: notes.Soul})
}

func (r *Role) OnStop(fn hook.Handler) {
	r.Agent.Hooks = append(r.Agent.Hooks, hook.Hook{Event: hook.Stop, Handler: fn})
}

func (r *Role) OnFailure(fn hook.Handler) {
	r.Agent.Hooks = append(r.Agent.Hooks, hook.Hook{Event: hook.Failed, Handler: fn})
}

func (r *Role) Plain(ctx context.Context) {
	r.Agent.Tools = nil
	r.Agent.Choice = llm.ToolChoice{Mode: "none"}
}

func (r *Role) Resume(ctx context.Context) runagent.Snapshot {
	if log := r.Log; log != nil {
		cp, items, found, err := log.Load(ctx, r.Input.RunID)
		if err == nil && found {
			return runagent.Snapshot{Cursor: cp, Items: runagent.View(items)}
		}
	}
	if v := r.Work.Resume; v != nil {
		return runagent.Snapshot{Cursor: v.Cursor, Items: v.Items}
	}
	return runagent.Snapshot{}
}
