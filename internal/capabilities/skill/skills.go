// Package skill loads the guidance files exposed to the model.
package skill

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"gopkg.in/yaml.v3"
	"io"
	"io/fs"

	"slices"
	"strings"
)

const maxSkillSize = 128 << 10

type Source struct {
	Type     string `json:"type"`
	ID       string `json:"id"`
	Revision string `json:"revision"`
}

type Skill struct {
	snapshot               fs.FS
	ID                     string `json:"id"`
	Name                   string `json:"name"`
	Description            string `json:"description"`
	Amends                 string `json:"amends,omitempty"`
	Version                string `json:"-"`
	Body                   string `json:"-"`
	reader                 ResourceReader
	rootDir                string
	dirName                string
	descriptor             []byte
	mainDigest             string
	reviewedRevision       string
	sources                []Source
	problem                string
	excludeFromPrompt      bool
	category               string
	builtin                bool
	requiresLocalResources bool
	resourceVersions       map[string][sha256.Size]byte
}

// ParseManaged reads one installed package and captures all resource revisions.
// Directories without a package are ignored. Invalid packages remain visible
// for diagnostics, with their instruction bodies withheld.
func ParseManaged(source fs.FS, reader ResourceReader, rootDir, id string, bundled bool) (Skill, bool) {
	body, bodyErr := readSkill(source, id+"/SKILL.md")
	descriptor, descriptorErr := readSkill(source, id+"/skill.yaml")
	if errors.Is(bodyErr, fs.ErrNotExist) && errors.Is(descriptorErr, fs.ErrNotExist) {
		return Skill{}, false
	}
	skill, parseErr := parse(id, string(body))
	if parseErr != nil {
		skill = Skill{ID: id, Name: id}
	}
	skill.reader = reader
	skill.rootDir, skill.builtin, skill.dirName = rootDir, bundled, id
	if bodyErr == nil {
		hash := sha256.Sum256(body)
		skill.mainDigest = hex.EncodeToString(hash[:])
	}
	if descriptorErr == nil {
		skill.descriptor = descriptor
		skill.applyDescriptor(descriptor)
	}
	if bodyErr != nil || parseErr != nil || descriptorErr != nil && !errors.Is(descriptorErr, fs.ErrNotExist) {
		skill.problem = "load_failed"
	}
	problem := skill.problem
	skill.problem = ""
	versionErr := skill.version(body)
	skill.problem = problem
	if versionErr != nil {
		skill.problem = "load_failed"
	}
	if skill.problem != "" {
		// Unusable records retain a stable, nonempty revision without exposing errors or paths.
		digest := sha256.Sum256([]byte(rootDir + "\x00" + id + "\x00" + string(body) + "\x00" + string(descriptor) + "\x00" + skill.Version + "\x00" + skill.problem))
		skill.Version = hex.EncodeToString(digest[:])
		skill.Body = ""
	}
	kind := "skills_dir"
	if skill.builtin {
		kind = "builtin"
	}
	skill.sources = []Source{{Type: kind, ID: id, Revision: skill.Version}}

	return skill, true
}

func (skill Skill) Conflict(previous Skill) Skill {
	sources := append(slices.Clone(previous.sources), skill.sources...)
	digest := sha256.Sum256([]byte(previous.Version + "\x00" + skill.Version))
	skill = Skill{ID: skill.ID, Name: skill.ID, Version: hex.EncodeToString(digest[:]), problem: "source_conflict", sources: sources}
	return skill
}
func (item Skill) ResolveAmendment(base Skill) Skill {
	if item.problem == "" && item.Amends != "" {

		switch {
		case base.ID != item.Amends || base.Amends != "" || base.mainDigest == "":
			item.problem = "amendment_base_unavailable"
		case base.mainDigest != item.reviewedRevision:
			item.problem = "amendment_revision_mismatch"
		}
		if item.problem != "" {
			item.Body = ""
		}
	}
	return item
}

func (s Skill) Usable() bool { return s.problem == "" }

func readSkill(source fs.FS, name string) ([]byte, error) {
	info, err := fs.Stat(source, name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("skill file must be regular")
	}
	f, err := source.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, maxSkillSize+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxSkillSize {
		return nil, errors.New("skill exceeds file size limit")
	}
	return body, nil
}

func parse(id, input string) (Skill, error) {
	text := strings.ReplaceAll(input, "\r\n", "\n")
	result := Skill{ID: id, Name: id, Body: strings.TrimSpace(text)}
	header, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return result, nil
	}
	before, body, ok := strings.Cut(header, "\n---\n")
	if !ok {
		before, ok = strings.CutSuffix(header, "\n---")
		if !ok {
			return Skill{}, errors.New("skill metadata is missing its closing delimiter")
		}
	}
	result.Body = strings.TrimSpace(body)
	var metadata struct {
		Name        string            `yaml:"name"`
		Description string            `yaml:"description"`
		Requires    []string          `yaml:"requires"`
		Metadata    map[string]string `yaml:"metadata"`
	}
	if err := yaml.Unmarshal([]byte(before), &metadata); err != nil {
		return Skill{}, err
	}
	if name := strings.TrimSpace(metadata.Name); name != "" {
		result.Name = name
	}
	if title := metadata.Metadata["title"]; title != "" {
		result.Name = title
	}
	result.Description = strings.TrimSpace(metadata.Description)
	for _, requirement := range metadata.Requires {
		if requirement != localResources {
			result.problem = "unsupported_requirement"
			continue
		}
		result.requiresLocalResources = true
	}
	return result, nil
}

func (s *Skill) version(manifest []byte) error {
	sum := sha256.New()
	sourceID := s.rootDir
	if s.builtin {
		sourceID = ""
	}
	_, _ = sum.Write([]byte(sourceID + "\x00"))
	_, _ = sum.Write(manifest)
	if s.descriptor != nil {
		fmt.Fprintf(sum, "\x00skill.yaml\x00%s\x00", s.dirName)
		_, _ = sum.Write(s.descriptor)
	}
	if s.requiresLocalResources || s.builtin {
		paths, err := s.ResourcePaths()
		if err != nil {
			return err
		}
		versions := make(map[string][sha256.Size]byte, len(paths))
		for _, path := range paths {
			body, err := s.ReadResource(path)
			if err != nil {
				return err
			}
			digest := sha256.Sum256([]byte(body))
			versions[path] = digest
			fmt.Fprintf(sum, "\x00%s\x00", path)
			_, _ = sum.Write(digest[:])
		}
		s.resourceVersions = versions
	}
	s.Version = hex.EncodeToString(sum.Sum(nil))
	return nil
}
