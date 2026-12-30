package identity

import (
	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
)

type DocumentService interface {
	Read() (identitydata.Profile, error)
	HasSavedName() (bool, error)
	Update(update Update) (identitydata.Profile, error)
	ReadPersonaDocument(id persona.PersonaDocumentID) (persona.PersonaDocument, error)
	SavePersonaDocument(id persona.PersonaDocumentID, markdown, version string) (persona.PersonaDocument, error)
}
