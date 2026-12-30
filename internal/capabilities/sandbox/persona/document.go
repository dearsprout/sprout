// Package persona names the assistant documents that file tools must save through
// the document service instead of writing directly.
package persona

import (
	"errors"
	"time"
)

var ErrPersonaDocumentChanged = errors.New("document_changed")

type PersonaDocumentID string

const (
	IdentityDocument PersonaDocumentID = "identity"
	SoulDocument     PersonaDocumentID = "soul"
	UserDocument     PersonaDocumentID = "user"
	MemoryDocument   PersonaDocumentID = "memory"
	AgentsDocument   PersonaDocumentID = "agents"
)

func IDs() []PersonaDocumentID {
	return []PersonaDocumentID{IdentityDocument, SoulDocument, UserDocument, MemoryDocument, AgentsDocument}
}

func (id PersonaDocumentID) Filename() string {
	switch id {
	case IdentityDocument:
		return "IDENTITY.md"
	case SoulDocument:
		return "SOUL.md"
	case UserDocument:
		return "USER.md"
	case MemoryDocument:
		return "MEMORY.md"
	case AgentsDocument:
		return "AGENTS.md"
	default:
		return ""
	}
}

func Filenames() []string {
	ids := IDs()
	names := make([]string, len(ids))
	for i, id := range ids {
		names[i] = id.Filename()
	}
	return names
}

type PersonaDocument struct {
	ID         PersonaDocumentID `json:"id"`
	Filename   string            `json:"filename"`
	Markdown   string            `json:"markdown"`
	Version    string            `json:"version"`
	Exists     bool              `json:"exists"`
	Editable   bool              `json:"editable"`
	ModifiedAt *time.Time        `json:"modifiedAt,omitempty"`
}
