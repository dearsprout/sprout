package memory

import (
	"context"

	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
)

type PersonaStore interface {
	AssistantHome() string
	ReadPersonaDocument(persona.PersonaDocumentID) (persona.PersonaDocument, error)
	ValidatePersonaDocument(persona.PersonaDocumentID, string) error
	ReadPersonaBatch(...persona.PersonaDocumentID) ([]persona.PersonaDocument, error)
	CommitPersonaBatch(context.Context, []persona.PersonaDocument, func(int) (string, error), func() error) error
}

type Files struct{ persona PersonaStore }

func NewFiles(store PersonaStore) *Files { return &Files{persona: store} }
