package skill

import recorderr "github.com/dearsprout/sprout/internal/shared/record"

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"
)

// Research resources are read-only excerpts. The full registered file is
// hashed under maxSkillSize; only a bounded UTF-8 prefix reaches the model.
const ResearchResourceLimit = 8 << 10
const ResearchResourceCount = 3
const ResearchResourceTotalLimit = ResearchResourceCount * ResearchResourceLimit

type ResearchResourceUse struct {
	Path       string `json:"path"`
	Digest     string `json:"digest"`
	BodyDigest string `json:"bodyDigest"`
	Bytes      int    `json:"bytes"`
	Mode       uint32 `json:"mode"`
	Truncated  bool   `json:"truncated,omitempty"`
}

type ResearchResourceDocument struct {
	Body string              `json:"body"`
	Use  ResearchResourceUse `json:"use"`
}

func (u ResearchUse) Equal(other ResearchUse) bool {
	return u.ID == other.ID && u.Version == other.Version && u.Revision == other.Revision && u.Scope == other.Scope && u.BodyDigest == other.BodyDigest && slices.Equal(u.Resources, other.Resources)
}

func researchDigest(body string) string {
	digest := sha256.Sum256([]byte(body))
	return hex.EncodeToString(digest[:])
}

// A resource must be explicitly named in the already authorized main body.
// Token boundaries prevent a URL, parent path or filename suffix from naming
// an unrelated registered resource. No attachment is opened for discovery.
func ResearchMentionsResource(body, name string) bool {
	if name == "" {
		return false
	}
	delimiter := func(b byte) bool { return strings.ContainsRune(" \t\r\n`\"'()[]<>,;", rune(b)) }
	for offset := 0; offset < len(body); {
		at := strings.Index(body[offset:], name)
		if at < 0 {
			return false
		}
		at += offset
		end := at + len(name)
		start := at
		if start >= 2 && body[start-2:start] == "./" {
			start -= 2
		}
		if (start == 0 || delimiter(body[start-1])) && (end == len(body) || delimiter(body[end]) || body[end] == '#') {
			return true
		}
		offset = end
	}
	return false
}

func (s Skill) researchResourcePaths() []string {
	result := []string{}
	for _, name := range slices.Sorted(maps.Keys(s.resourceVersions)) {
		if s.validResource(name) && ResearchMentionsResource(s.Body, name) {
			result = append(result, name)
		}
	}
	return result
}

func (d ResearchResourceDocument) Valid() bool {
	u := d.Use
	if u.Path == "" || u.Bytes < 0 || u.Bytes > maxSkillSize || len(d.Body) > ResearchResourceLimit || !utf8.ValidString(d.Body) || strings.ContainsRune(d.Body, 0) || u.BodyDigest != researchDigest(d.Body) {
		return false
	}
	if u.Truncated {
		return u.Bytes > ResearchResourceLimit && len(d.Body) >= ResearchResourceLimit-3 && len(u.Digest) == 64
	}
	return len(d.Body) == u.Bytes && u.Digest == u.BodyDigest
}

func (s Skill) researchReadResource(name string) (ResearchResourceDocument, error) {
	var result ResearchResourceDocument
	expected, ok := s.resourceVersions[name]
	if !ok || !s.validResource(name) || !ResearchMentionsResource(s.Body, name) {
		return result, ErrUnavailable
	}
	source, closeSource, err := s.resourceFS()
	if err != nil {
		return result, ErrUnavailable
	}
	defer closeSource()
	// Reject a currently non-regular replacement before opening it (for example
	// a FIFO); verify the opened descriptor again below.
	info, err := fs.Stat(source, name)
	if err != nil || !info.Mode().IsRegular() {
		return result, ErrUnavailable
	}
	f, err := source.Open(name)
	if err != nil {
		return result, ErrUnavailable
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return result, ErrUnavailable
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSkillSize+1))
	if err != nil || len(data) > maxSkillSize || !utf8.Valid(data) || strings.ContainsRune(string(data), 0) || sha256.Sum256(data) != expected {
		return result, ErrUnavailable
	}
	body := string(data)
	u := ResearchResourceUse{Path: name, Digest: researchDigest(body), Bytes: len(body), Mode: uint32(info.Mode())}
	if len(body) > ResearchResourceLimit {
		end := ResearchResourceLimit
		for !utf8.ValidString(body[:end]) {
			end--
		}
		body, u.Truncated = body[:end], true
	}
	u.BodyDigest = researchDigest(body)
	return ResearchResourceDocument{Body: body, Use: u}, nil
}

func (s Skill) checkResearchResources(uses []ResearchResourceUse) error {
	if len(uses) > ResearchResourceCount {
		return ErrUnavailable
	}
	seen := map[string]bool{}
	for _, use := range uses {
		if seen[use.Path] {
			return ErrUnavailable
		}
		seen[use.Path] = true
		doc, err := s.researchReadResource(use.Path)
		if err != nil || doc.Use != use {
			return ErrUnavailable
		}
	}
	return nil
}

// ResearchReadResource only extends a verified main-document use. It never
// interprets scripts or follows links discovered inside a resource.
func (c *Catalog) ResearchReadResource(ctx context.Context, use ResearchUse, name string) (ResearchResourceDocument, ResearchUse, error) {
	var zero ResearchResourceDocument
	if len(use.Resources) >= ResearchResourceCount || name == "" {
		return zero, use, recorderr.ErrInvalid
	}
	if err := c.CheckResearchUses(ctx, []ResearchUse{use}); err != nil {
		return zero, use, err
	}
	item, err := c.find(use.ID)
	if err != nil {
		return zero, use, err
	}
	if !slices.Contains(item.researchResourcePaths(), name) {
		return zero, use, recorderr.ErrInvalid
	}
	for _, prior := range use.Resources {
		if prior.Path == name {
			return zero, use, recorderr.ErrInvalid
		}
	}
	doc, err := item.researchReadResource(name)
	if err != nil {
		return zero, use, err
	}
	updated := use
	updated.Resources = append(slices.Clone(use.Resources), doc.Use)
	if err = c.CheckResearchUses(ctx, []ResearchUse{updated}); err != nil {
		return zero, use, err
	}
	return doc, updated, nil
}
