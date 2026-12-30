// Package api defines the public values of the identity feature.
package api

import (
	source "github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
)

var ErrPersonaDocumentChanged = source.ErrPersonaDocumentChanged

type PersonaDocument = source.PersonaDocument
type PersonaDocumentID = source.PersonaDocumentID
