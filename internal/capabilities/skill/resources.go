package skill

import (
	"crypto/sha256"
	"errors"
	"io/fs"
	"maps"

	"path"
	"slices"
	"strings"

	"unicode/utf8"
)

// ResourceReader opens an isolated read-only directory. The caller releases it after use.
type ResourceReader interface {
	OpenRoot(directory, child string) (fs.FS, func(), error)
}

func (s Skill) resourceFS() (fs.FS, func(), error) {
	if s.problem != "" {
		return nil, nil, fs.ErrInvalid
	}
	dir := s.dirName
	if dir == "" {
		dir = s.ID
	}
	switch {
	case s.snapshot != nil:
		return s.snapshot, func() {}, nil
	case s.reader != nil:
		return s.reader.OpenRoot(s.rootDir, dir)
	default:
		return nil, nil, fs.ErrNotExist
	}
}

func (s Skill) hasEmbeddedTemplates() bool {
	return s.builtin && (s.ID == "sprout-app-building" || s.ID == "sprout-widget-design")
}

func (s Skill) validResource(name string) bool {
	if len(name) > 512 || !fs.ValidPath(name) || name == "." || name == "SKILL.md" ||
		strings.ContainsAny(name, "\\:\x00\r\n\t") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") {
			return false
		}
	}
	if s.snapshot != nil {
		_, ok := s.resourceVersions[name]
		return ok
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".md", ".txt", ".json", ".yaml", ".yml", ".csv", ".toml":
		return true
	case ".html":
		return s.hasEmbeddedTemplates() && strings.HasPrefix(name, "templates/")
	case ".js":
		return s.builtin && s.ID == "sprout-app-building" && strings.HasPrefix(name, "templates/")
	default:
		return false
	}
}

func (s Skill) ResourcePaths() ([]string, error) {
	if s.resourceVersions != nil {
		return slices.Sorted(maps.Keys(s.resourceVersions)), nil
	}
	out := make([]string, 0)
	source, closeSource, err := s.resourceFS()
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	defer closeSource()

	err = fs.WalkDir(source, ".", func(name string, d fs.DirEntry, cause error) error {
		if cause != nil {
			return cause
		}
		if d.IsDir() && name != "." && (strings.HasPrefix(d.Name(), ".") || strings.Count(name, "/") > 6) {
			return fs.SkipDir
		}
		if d.Type().IsRegular() && s.validResource(name) {
			out = append(out, name)
		}
		if len(out) >= 100 {
			return fs.SkipAll
		}
		return nil
	})
	return out, err
}

func (s Skill) ReadResource(name string) (string, error) {
	if !s.validResource(name) {
		return "", fs.ErrInvalid
	}
	expected, pinned := s.resourceVersions[name]
	if s.resourceVersions != nil && !pinned {
		return "", fs.ErrNotExist
	}
	source, closeSource, err := s.resourceFS()
	if err != nil {
		return "", err
	}
	defer closeSource()

	info, err := fs.Stat(source, name)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fs.ErrInvalid
	}
	data, err := readSkill(source, name)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
		return "", fs.ErrInvalid
	}
	if pinned && sha256.Sum256(data) != expected {
		return "", fs.ErrInvalid
	}
	return string(data), nil
}
