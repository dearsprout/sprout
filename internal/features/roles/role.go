package roles

import (
	"context"
	"errors"
	"time"

	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	"github.com/dearsprout/sprout/internal/capabilities/skill"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	"github.com/dearsprout/sprout/internal/features/tool/dispatch"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/hook"
)

type Documents interface {
	AssistantHome() string
	ForWork(context.Context, workdata.Work) (identitydata.Profile, identitydata.PersonaMarkdown)
	StylePreferences(context.Context) string
}
type services struct {
	*assistantdata.Role
	documents Documents
}

func Bind(r *assistantdata.Role, documents Documents) {
	if reg, ok := r.Registry.(interface{ Paths() workspacefs.Paths }); ok {
		r.Paths = reg.Paths()
	}
	if r.Paths.AssistantHome == "" && documents != nil {
		r.Paths.AssistantHome = documents.AssistantHome()
	}
	r.Support = &services{Role: r, documents: documents}
}

func (*services) PersonaGuidance(ctx context.Context, notes identitydata.PersonaMarkdown) string {
	return identitydata.PersonaGuidance(ctx, notes)
}

func (r *services) SystemPrompt(ctx context.Context, w workdata.Work, catalog []skill.Skill, now time.Time, profile identitydata.Profile) string {
	return SystemPrompt(ctx, w, catalog, now, profile, r.Paths.AssistantHome)
}

func (r *services) Failure(ctx context.Context, err error) error {
	if errors.Is(err, skill.ErrUnavailable) {
		err = skill.ErrUnavailable
	}
	for _, h := range r.Agent.Hooks {
		if h.Event == hook.Failed {
			_, e := h.Handler(ctx, hook.Payload{Event: hook.Failed, RunID: r.Work.ID, Failure: err})
			return e
		}
	}
	return r.Store.Finish(ctx, r.Work, "", err.Error())
}

func (r *services) Persona(ctx context.Context) (identitydata.Profile, identitydata.PersonaMarkdown) {
	if r.documents == nil {
		return identitydata.Profile{Name: identitydata.DefaultName}, identitydata.PersonaMarkdown{}
	}
	return r.documents.ForWork(ctx, r.Work)
}

func (r *services) StylePreferences(ctx context.Context) string {
	if r.documents == nil {
		return ""
	}
	return r.documents.StylePreferences(ctx)
}

func (r *services) DeclareTools(ctx context.Context, discover bool) error {
	return dispatch.DeclareTools(ctx, r.Role, discover)
}
