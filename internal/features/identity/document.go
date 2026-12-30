// Package identity stores the personal assistant's identity document and appearance assets.
package identity

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"gopkg.in/yaml.v3"
)

type Update struct {
	Name        *string `json:"name"`
	Character   *string `json:"character"`
	Vibe        *string `json:"vibe"`
	Emoji       *string `json:"emoji"`
	Tagline     *string `json:"tagline"`
	Description *string `json:"description"`
}

type Documents struct {
	changed recorderr.Signal
	home    string
	mu      sync.Mutex
}

func NewDocuments(home string) *Documents {
	return &Documents{home: home}
}

func (d *Documents) AssistantHome() string {
	if d == nil {
		return ""
	}
	return d.home
}

func (d *Documents) IdentityChanges() <-chan struct{} { return d.changed.Watch() }

func (d *Documents) Read() (identitydata.Profile, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	frontmatter, body, err := d.load()
	if err != nil {
		return identitydata.Profile{}, err
	}
	return profile(frontmatter, body), nil
}

// HasSavedName distinguishes an explicit stored name (including "Sprout") from
// the default profile or an identity document containing only prose.
func (d *Documents) HasSavedName() (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	frontmatter, _, err := d.load()
	if err != nil {
		return false, err
	}
	name, ok := getValue(frontmatter, "name")
	return ok && strings.TrimSpace(name) != "", nil
}

func (d *Documents) Update(update Update) (identitydata.Profile, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	frontmatter, body, err := d.load()
	if err != nil {
		return identitydata.Profile{}, err
	}
	changed := false
	for _, field := range []struct {
		key   string
		value *string
	}{
		{"name", update.Name}, {"character", update.Character},
		{"vibe", update.Vibe}, {"emoji", update.Emoji},
		{"tagline", update.Tagline}, {"description", update.Description},
	} {
		if field.value == nil {
			continue
		}
		value := strings.TrimSpace(*field.value)
		if !validProfileField(field.key, value) || (field.key == "name" && value == "") {
			return identitydata.Profile{}, fmt.Errorf("%w: invalid identity %s", recorderr.ErrInvalid, field.key)
		}
		setValue(frontmatter, field.key, value)
		changed = true
	}
	p := profile(frontmatter, body)
	if !changed {
		return p, nil
	}
	metadata, err := yaml.Marshal(frontmatter)
	if err != nil {
		return identitydata.Profile{}, err
	}
	contents := bytes.Join([][]byte{[]byte("---\n"), metadata, []byte("---\n"), body}, nil)
	if len(contents) > maxPersonaDocumentBytes {
		return identitydata.Profile{}, fmt.Errorf("%w: identity document is too large", recorderr.ErrInvalid)
	}
	if err := WriteAtomic(filepath.Join(d.home, persona.IdentityDocument.Filename()), contents); err != nil {
		return identitydata.Profile{}, fmt.Errorf("write identity document: %w", err)
	}
	d.changed.Notify()
	return p, nil
}

func (d *Documents) load() (*yaml.Node, []byte, error) {
	document, err := d.readPersonaDocument(persona.IdentityDocument)
	if err != nil {
		return nil, nil, err
	}
	return parseIdentity([]byte(document.Markdown))
}

func parseIdentity(data []byte) (*yaml.Node, []byte, error) {
	root := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	first, rest, ok := bytes.Cut(data, []byte("\n"))
	if !ok || string(bytes.TrimSuffix(first, []byte("\r"))) != "---" {
		return root, data, nil
	}
	for offset := 0; offset < len(rest); {
		line, after, newline := bytes.Cut(rest[offset:], []byte("\n"))
		if string(bytes.TrimSuffix(line, []byte("\r"))) == "---" {
			if len(bytes.TrimSpace(rest[:offset])) == 0 {
				return root, after, nil
			}
			var document yaml.Node
			if err := yaml.Unmarshal(rest[:offset], &document); err != nil || len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
				return nil, nil, errors.New("invalid identity frontmatter")
			}
			return document.Content[0], after, nil
		}
		if !newline {
			break
		}
		offset += len(line) + 1
	}
	return nil, nil, errors.New("identity frontmatter is missing its closing delimiter")
}

func profile(frontmatter *yaml.Node, body []byte) identitydata.Profile {
	value := func(key string) string {
		if value, ok := getValue(frontmatter, key); ok {
			return strings.TrimSpace(value)
		}
		for line := range strings.SplitSeq(string(body), "\n") {
			line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
			sep := strings.IndexAny(line, ":：")
			if sep < 0 {
				continue
			}
			label := strings.Trim(line[:sep], "* _")
			switch label {
			case "性格":
				label = "character"
			case "气质":
				label = "vibe"
			case "标志表情":
				label = "emoji"
			}
			if strings.EqualFold(label, key) {
				_, n := utf8.DecodeRuneInString(line[sep:])
				value := strings.TrimSpace(strings.TrimPrefix(line[sep+n:], "**"))
				if strings.HasPrefix(value, "_(") && strings.HasSuffix(value, ")_") ||
					strings.HasPrefix(value, "_（") && strings.HasSuffix(value, "）_") {
					return ""
				}
				return value
			}
		}
		return ""
	}
	p := identitydata.Profile{Name: value("name"), Character: value("character"), Vibe: value("vibe"), Emoji: value("emoji"),
		Tagline: value("tagline"), Description: value("description")}
	if p.Name == "" || !validText(p.Name, 60, false) {
		p.Name = identitydata.DefaultName
	}
	return p
}

func getValue(root *yaml.Node, key string) (string, bool) {
	for i := 0; i+1 < len(root.Content); i += 2 {
		if strings.EqualFold(root.Content[i].Value, key) {
			v := root.Content[i+1]
			if v.Kind == yaml.ScalarNode {
				if v.ShortTag() == "!!null" {
					return "", true
				}
				return v.Value, true
			}
		}
	}
	return "", false
}

func setValue(root *yaml.Node, key, value string) {
	node := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if strings.EqualFold(root.Content[i].Value, key) {
			node.LineComment = root.Content[i+1].LineComment
			node.HeadComment = root.Content[i+1].HeadComment
			root.Content[i+1] = node
			return
		}
	}
	root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, node)
}

func validText(value string, limit int, multiline bool) bool {
	return utf8.ValidString(value) && utf8.RuneCountInString(value) <= limit && strings.IndexFunc(value, func(r rune) bool {
		return unicode.IsControl(r) && !(multiline && (r == '\n' || r == '\t'))
	}) == -1
}

var profileFieldLimits = map[string]int{
	"name": 60, "character": 120, "vibe": 120, "emoji": 16, "tagline": 160, "description": 1000,
}

func validProfileField(key, value string) bool {
	return validText(value, profileFieldLimits[key], key == "description")
}

// WriteAtomic replaces a local identity or appearance file after writing and
// syncing its contents. The caller owns the parent directory.
func WriteAtomic(path string, contents []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".sprout-new-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(contents); err == nil {
		err = file.Sync()
	}
	err = errors.Join(err, file.Close())
	if err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
