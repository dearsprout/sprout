package skill

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"gopkg.in/yaml.v3"
	"io/fs"
	"regexp"
	"strings"
	"unicode/utf8"
)

var canonical = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

type frontmatter struct {
	Name          string
	Description   string
	License       string
	Compatibility string
	Metadata      map[string]string
	AllowedTools  string `yaml:"allowed-tools"`
}

// Parse accepts a single untrusted package. allowed-tools is descriptive
// only. No code in scripts/ is evaluated during discovery or reading.
func Parse(src fs.FS) (Skill, error) {
	var s Skill
	raw, err := readSkill(src, "SKILL.md")
	if err != nil {
		return s, err
	}
	header, ok := strings.CutPrefix(strings.ReplaceAll(string(raw), "\r\n", "\n"), "---\n")
	fields, body, end := strings.Cut(header+"\n", "\n---\n")
	if !ok || !end || !utf8.Valid(raw) {
		return s, fs.ErrInvalid
	}
	d := yaml.NewDecoder(strings.NewReader(fields))
	d.KnownFields(true)
	var m frontmatter
	if err = d.Decode(&m); err != nil {
		return s, err
	}
	if len(m.Name) > 64 || !canonical.MatchString(m.Name) || strings.TrimSpace(m.Description) == "" || utf8.RuneCountInString(m.Description) > 1024 || utf8.RuneCountInString(m.Compatibility) > 500 {
		return s, fs.ErrInvalid
	}
	s = Skill{ID: m.Name, Name: m.Name, Description: m.Description, Body: strings.TrimSpace(body), snapshot: src, resourceVersions: map[string][32]byte{}}
	if label := m.Metadata["title"]; label != "" {
		s.Name = label
	}
	switch m.Metadata["availability"] {
	case "", "enabled":
	case "hidden":
		s.excludeFromPrompt = true
	default:
		return Skill{}, errors.New("unsupported availability")
	}
	if id := m.Metadata["amends"]; id != "" {
		s.Amends, s.reviewedRevision = id, m.Metadata["reviewed_revision"]
		if !canonical.MatchString(id) || id == s.ID || !validReviewedRevision(s.reviewedRevision) {
			return Skill{}, errors.New("invalid amendment")
		}
	}
	if req := m.Metadata["requires"]; req != "" && req != localResources {
		return Skill{}, errors.New("unsupported requirement")
	} else {
		s.requiresLocalResources = req != ""
	}
	s.mainDigest = fmt.Sprintf("%x", sha256.Sum256(raw))
	h := sha256.New()
	h.Write(raw)
	size := 0
	err = fs.WalkDir(src, ".", func(name string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.Type()&fs.ModeSymlink != 0 {
			return fs.ErrInvalid
		}
		if e.IsDir() || name == "SKILL.md" {
			return nil
		}
		root, _, _ := strings.Cut(name, "/")
		if root != "assets" && root != "scripts" && root != "references" {
			return nil
		}
		if !e.Type().IsRegular() || len(s.resourceVersions) >= 100 {
			return fs.ErrInvalid
		}
		data, err := readSkill(src, name)
		if err != nil {
			return err
		}
		size += len(data)
		if size > 4<<20 {
			return fs.ErrInvalid
		}
		hash := sha256.Sum256(data)
		s.resourceVersions[name] = hash
		fmt.Fprintf(h, "\x00%s\x00%x", name, hash)
		s.requiresLocalResources = true
		return nil
	})
	if err != nil {
		return Skill{}, err
	}
	s.Version = hex.EncodeToString(h.Sum(nil))
	return s, nil
}
func (s Skill) AmendsRevision(base Skill) bool {
	return s.Amends == base.ID && s.reviewedRevision == base.mainDigest && base.Amends == "" && base.problem == ""
}
