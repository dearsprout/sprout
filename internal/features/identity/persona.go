package identity

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"gopkg.in/yaml.v3"
)

const maxPersonaDocumentBytes = 128 << 10

// EnsurePersona uses one captured template generation. An existing document,
// including an intentionally empty one, always belongs to the user.
func (d *Documents) EnsurePersona(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, id := range persona.IDs() {
		doc, err := d.readPersonaDocument(id)
		if err != nil {
			return err
		}
		if doc.Exists {
			continue
		}
		text := promptdata.Resolve(ctx, "memory/"+string(id))
		if err := ValidatePersonaDocument(id, text); err != nil {
			return fmt.Errorf("initialize %s: %w", doc.Filename, err)
		}
		f, err := os.OpenFile(filepath.Join(d.home, doc.Filename), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, err = f.WriteString(text)
		if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
			return err
		}
	}
	return nil
}

func (d *Documents) ReadPersonaDocument(id persona.PersonaDocumentID) (persona.PersonaDocument, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.readPersonaDocument(id)
}

func (d *Documents) SavePersonaDocument(id persona.PersonaDocumentID, markdown, version string) (persona.PersonaDocument, error) {
	if version == "" {
		return persona.PersonaDocument{}, fmt.Errorf("%w: document version is required", recorderr.ErrInvalid)
	}
	if err := ValidatePersonaDocument(id, markdown); err != nil {
		return persona.PersonaDocument{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	current, err := d.readPersonaDocument(id)
	if err != nil {
		return persona.PersonaDocument{}, err
	}
	// A response may have been lost after a successful save.
	if current.Exists && current.Markdown == markdown {
		return current, nil
	}
	if current.Version != version {
		return persona.PersonaDocument{}, persona.ErrPersonaDocumentChanged
	}
	if err := WriteAtomic(filepath.Join(d.home, current.Filename), []byte(markdown)); err != nil {
		return persona.PersonaDocument{}, err
	}
	if id == persona.IdentityDocument {
		d.changed.Notify()
	}
	return d.readPersonaDocument(id)
}

// ValidatePersonaDocument allows a caller to reject invalid content before
// recording an effect intent. SavePersonaDocument repeats this validation.
func ValidatePersonaDocument(id persona.PersonaDocumentID, markdown string) error {
	if id.Filename() == "" {
		return recorderr.ErrNotFound
	}
	if !validMarkdown(markdown) {
		return fmt.Errorf("%w: document must be UTF-8 Markdown within 128 KiB", recorderr.ErrInvalid)
	}
	if id == persona.IdentityDocument {
		if err := validateIdentityMarkdown(markdown); err != nil {
			return fmt.Errorf("%w: %v", recorderr.ErrInvalid, err)
		}
	}
	return nil
}

func (d *Documents) readPersonaDocument(id persona.PersonaDocumentID) (persona.PersonaDocument, error) {
	name := id.Filename()
	if name == "" {
		return persona.PersonaDocument{}, recorderr.ErrNotFound
	}
	document := persona.PersonaDocument{ID: id, Filename: name, Version: "missing", Editable: true}
	file, err := os.OpenFile(filepath.Join(d.home, name), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return document, nil
	}
	if err != nil {
		return persona.PersonaDocument{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return persona.PersonaDocument{}, err
	}
	if !info.Mode().IsRegular() {
		return persona.PersonaDocument{}, errors.New("persona document is not a regular file")
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok && stat.Nlink > 1 {
		return persona.PersonaDocument{}, fmt.Errorf("%w: persona document has multiple links", os.ErrPermission)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxPersonaDocumentBytes+1))
	if err != nil {
		return persona.PersonaDocument{}, err
	}
	if !validMarkdown(string(data)) {
		return persona.PersonaDocument{}, errors.New("invalid persona document")
	}
	updated := info.ModTime().UTC()
	document.Markdown = string(data)
	document.ModifiedAt = &updated
	document.Exists = true
	document.Version = fmt.Sprintf("%d-%x", updated.UnixNano(), sha256.Sum256(data))
	return document, nil
}

func validMarkdown(markdown string) bool {
	return len(markdown) <= maxPersonaDocumentBytes && utf8.ValidString(markdown) && !strings.ContainsRune(markdown, 0)
}

func validateIdentityMarkdown(markdown string) error {
	first, _, hasBody := strings.Cut(strings.TrimPrefix(markdown, "\ufeff"), "\n")
	if !hasBody && strings.TrimSuffix(first, "\r") == "---" {
		return errors.New("identity frontmatter is missing its closing delimiter")
	}
	fields, _, err := parseIdentity([]byte(markdown))
	if err != nil {
		return err
	}
	seen := make(map[string]bool)
	for i := 0; i < len(fields.Content); i += 2 {
		key := strings.ToLower(fields.Content[i].Value)
		if _, known := profileFieldLimits[key]; !known {
			continue
		}
		if seen[key] {
			return fmt.Errorf("duplicate identity field %s", key)
		}
		seen[key] = true
		value := fields.Content[i+1]
		if value.Kind != yaml.ScalarNode {
			return fmt.Errorf("invalid identity field %s", key)
		}
		tag := value.ShortTag()
		if tag != "!!null" && (tag != "!!str" || !validProfileField(key, strings.TrimSpace(value.Value))) {
			return fmt.Errorf("invalid identity field %s", key)
		}
	}
	return nil
}

type personaScope uint8

const (
	personaNameOnly personaScope = iota
	personaAssistant
	personaFull
)

// ReadPersona resolves the saved profile and prompt documents under one lock.
// A bad document leaves the other, independent documents usable.
func (d *Documents) ReadPersona() (identitydata.Profile, identitydata.PersonaMarkdown, error) {
	return d.readPersona(personaFull)
}

func (d *Documents) readPersona(scope personaScope) (identitydata.Profile, identitydata.PersonaMarkdown, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	notes, readErr := d.readContextDocuments(scope)
	fields, body, err := parseIdentity([]byte(notes.Identity))
	notes.Identity = string(body)
	if err != nil {
		return identitydata.Profile{Name: identitydata.DefaultName}, notes, errors.Join(readErr, err)
	}
	p := profile(fields, body)
	if scope == personaNameOnly {
		return identitydata.Profile{Name: p.Name}, identitydata.PersonaMarkdown{}, readErr
	}
	return p, notes, readErr
}

// ReadContextDocuments includes structured identity fields. Partial reads
// must not become a valid background snapshot.
func (d *Documents) ReadContextDocuments() (identitydata.PersonaMarkdown, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	notes, err := d.readContextDocuments(personaFull)
	if err != nil {
		return identitydata.PersonaMarkdown{}, err
	}
	return notes, nil
}

func (d *Documents) readContextDocuments(scope personaScope) (identitydata.PersonaMarkdown, error) {
	identity, identityErr := d.readPersonaDocument(persona.IdentityDocument)
	notes := identitydata.PersonaMarkdown{Identity: identity.Markdown}
	if scope != personaFull {
		// Profile fields can also be inferred from lines in the Markdown body.
		notes.Identity = identitydata.VisiblePersonaText(notes.Identity)
	}
	if scope == personaNameOnly {
		return notes, identityErr
	}
	soul, soulErr := d.readPersonaDocument(persona.SoulDocument)
	notes.Soul = soul.Markdown
	if scope == personaAssistant {
		return notes, errors.Join(identityErr, soulErr)
	}
	user, userErr := d.readPersonaDocument(persona.UserDocument)
	memory, memoryErr := d.readPersonaDocument(persona.MemoryDocument)
	agents, agentsErr := d.readPersonaDocument(persona.AgentsDocument)
	notes.User, notes.Memory, notes.Agents = user.Markdown, memory.Markdown, agents.Markdown
	return notes, errors.Join(identityErr, soulErr, userErr, memoryErr, agentsErr)
}

func (d *Documents) ValidatePersonaDocument(id persona.PersonaDocumentID, markdown string) error {
	return ValidatePersonaDocument(id, markdown)
}

// ReadPersonaBatch takes a consistent snapshot under the same lock as manual edits.
func (d *Documents) ReadPersonaBatch(ids ...persona.PersonaDocumentID) ([]persona.PersonaDocument, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	docs := make([]persona.PersonaDocument, len(ids))
	for i, id := range ids {
		doc, err := d.readPersonaDocument(id)
		if err != nil {
			return nil, err
		}
		docs[i] = doc
	}
	return docs, nil
}

// CommitPersonaBatch holds the edit lock across version checks, the optional
// archive and each atomic replacement. The callbacks must not reacquire it.
func (d *Documents) CommitPersonaBatch(ctx context.Context, originals []persona.PersonaDocument, render func(int) (string, error), archive func() error) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	next := make([]string, len(originals))
	for i, doc := range originals {
		current, err := d.readPersonaDocument(doc.ID)
		if err != nil {
			return err
		}
		if current.Version != doc.Version {
			return persona.ErrPersonaDocumentChanged
		}
		if next[i], err = render(i); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := archive(); err != nil {
		return err
	}
	for i, doc := range originals {
		if doc.Markdown == next[i] {
			continue
		}
		if err := WriteAtomic(filepath.Join(d.home, doc.ID.Filename()), []byte(next[i])); err != nil {
			return err
		}
		saved, err := d.readPersonaDocument(doc.ID)
		if err != nil {
			return err
		}
		if saved.Markdown != next[i] {
			return persona.ErrPersonaDocumentChanged
		}
	}
	return nil
}
