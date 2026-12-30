package skill

import (
	"bytes"
	"encoding/hex"
	"gopkg.in/yaml.v3"
	"io"
	"regexp"
	"strings"
)

var skillID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// Keep the original descriptor bytes for revision binding. A recognized field
// is not proof that its original host behavior is supported by this host.
func (s *Skill) applyDescriptor(raw []byte) {
	// Recover the declared identity before checking supported fields. An invalid
	// candidate with a valid name must still conflict with another source of it.
	var fields map[string]yaml.Node
	identity := yaml.NewDecoder(bytes.NewReader(raw))
	var extra yaml.Node
	if identity.Decode(&fields) != nil || identity.Decode(&extra) != io.EOF {
		s.problem = "load_failed"
		return
	}
	name := fields["name"]
	if name.Kind != yaml.ScalarNode || name.Tag != "!!str" || !skillID.MatchString(name.Value) {
		s.problem = "load_failed"
		return
	}
	s.ID, s.Name = name.Value, name.Value
	var descriptor struct {
		Name            string    `yaml:"name"`
		Title           string    `yaml:"title"`
		Description     string    `yaml:"description"`
		Category        string    `yaml:"category"`
		IncludeInPrompt *bool     `yaml:"include_in_prompt"`
		Requires        []string  `yaml:"requires"`
		Availability    yaml.Node `yaml:"availability"`
		Amends          yaml.Node `yaml:"amends"`
	}
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	decoder.KnownFields(true)
	if err := decoder.Decode(&descriptor); err != nil {
		s.problem = "unsupported_descriptor"
		return
	}
	if title := strings.TrimSpace(descriptor.Title); title != "" {
		s.Name = title
	}
	s.Description, s.category = descriptor.Description, descriptor.Category
	s.excludeFromPrompt = descriptor.IncludeInPrompt != nil && !*descriptor.IncludeInPrompt
	for _, requirement := range descriptor.Requires {
		if requirement == localResources {
			s.requiresLocalResources = true
		} else {
			s.problem = "unsupported_requirement"
		}
	}
	if descriptor.Amends.Kind != 0 {
		var amend struct {
			Skill            string `yaml:"skill"`
			ReviewedRevision string `yaml:"reviewed_revision"`
		}
		rawMap := descriptor.Amends
		if rawMap.Kind != yaml.MappingNode || len(rawMap.Content) != 4 ||
			rawMap.Decode(&amend) != nil || !skillID.MatchString(amend.Skill) ||
			amend.Skill == s.ID || !validReviewedRevision(amend.ReviewedRevision) {
			s.problem = "unsupported_amends"
		} else {
			s.Amends, s.reviewedRevision = amend.Skill, strings.ToLower(amend.ReviewedRevision)
		}
	}
	// The fixed original manifests are observed, but their availability evaluator
	// has not yet been verified. No true/false value is interpreted as permission.
	if descriptor.Availability.Kind != 0 {
		s.problem = "host_unverified"
	}
}

func validReviewedRevision(value string) bool {
	if len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}
