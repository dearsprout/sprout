package identity

import (
	"context"
	"log/slog"

	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
	mb "github.com/dearsprout/sprout/internal/features/mailbox/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func (d *Documents) ForWork(ctx context.Context, work workdata.Work) (identitydata.Profile, identitydata.PersonaMarkdown) {
	fallback := identitydata.Profile{Name: identitydata.DefaultName}
	var scope personaScope
	switch {
	case d == nil || work.Kind == workdata.KindResearch:
		return fallback, identitydata.PersonaMarkdown{}
	case work.Kind == workdata.KindSubagent && work.DelegationRole == workdata.DelegationAppBuilder:
		// The same model designs the page and writes the user-facing summary.
		scope = personaNameOnly
	case work.DelegationRole != "":
		return fallback, identitydata.PersonaMarkdown{}
	case work.Kind == mb.Kind || work.Kind == workdata.KindChat && work.DelegationContinuation && work.AvatarOutcome == "":
		scope = personaAssistant
	case work.Kind == workdata.KindChat && !work.Scheduled:
		scope = personaFull
	default:
		profile, err := d.Read()
		if err != nil {
			slog.WarnContext(ctx, "use default assistant identity")
			return fallback, identitydata.PersonaMarkdown{}
		}
		return profile, identitydata.PersonaMarkdown{}
	}
	profile, notes, err := d.readPersona(scope)
	if err != nil {
		slog.WarnContext(ctx, "skip unreadable persona documents")
	}
	return profile, notes
}

// Delegated work can read just the style section without loading the other
// persona documents or changing the profile used by its role.
func (d *Documents) StylePreferences(ctx context.Context) string {
	if d == nil {
		return ""
	}
	doc, err := d.ReadPersonaDocument(persona.UserDocument)
	if err != nil {
		slog.WarnContext(ctx, "skip unreadable persona documents")
		return ""
	}
	return identitydata.StylePreferences(doc.Markdown)
}
