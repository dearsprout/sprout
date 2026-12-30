package contract

import (
	"crypto/sha256"
	"encoding/hex"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const CapabilityResearchVersion = 2

type CapabilityResourceSelection struct {
	SkillID string `json:"skillId"`
	Path    string `json:"path"`
}

type CapabilityConnectorSearch struct {
	Query       string                                 `json:"query"`
	Status      string                                 `json:"status"`
	Definitions []connectorcontract.ResearchDefinition `json:"definitions"`
	Truncated   bool                                   `json:"truncated,omitempty"`
}

type CapabilityUnavailable struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// CapabilityResearch is private, session-bound evidence. Skill instructions are
// untrusted data, not policy or permission; no research step executes them.
type CapabilityResearch struct {
	Version          int                           `json:"version"`
	SessionID        string                        `json:"sessionId"`
	Status           string                        `json:"status"`
	Queries          []string                      `json:"queries"`
	Searches         []skills.ResearchSearch       `json:"skillSearches"`
	Connectors       []CapabilityConnectorSearch   `json:"connectorSearches"`
	Selected         []string                      `json:"selectedSkillIds,omitempty"`
	Documents        []skills.ResearchDocument     `json:"documents"`
	Unavailable      []CapabilityUnavailable       `json:"unavailable,omitempty"`
	Uses             []skills.ResearchUse          `json:"uses,omitempty"`
	ResourceSelected []CapabilityResourceSelection `json:"resourceSelected,omitempty"`
	Inventory        []skills.ResearchEntry        `json:"inventory,omitempty"`
}

func (r *CapabilityResearch) Valid(sessionID string) bool {
	if r == nil {
		return true
	}
	if r.Version != CapabilityResearchVersion || r.SessionID == "" || r.SessionID != sessionID || len(r.Queries) > 3 || len(r.Searches) > len(r.Queries) || len(r.Connectors) > len(r.Queries) || len(r.Selected) > 3 || len(r.Documents) > 3 || len(r.Unavailable) > 3 || len(r.Uses) != len(r.Documents) {
		return false
	}
	switch r.Status {
	case "queries_selected", "searched", "selected", "main_read", "resources_selected", "complete":
	default:
		return false
	}
	if (r.Status == "queries_selected" || r.Status == "searched") && (len(r.Selected) != 0 || len(r.Documents) != 0 || len(r.Unavailable) != 0) {
		return false
	}
	if len(r.Searches) != len(r.Connectors) {
		return false
	}
	if len(r.ResourceSelected) > skills.ResearchResourceCount {
		return false
	}
	if r.Status != "resources_selected" && r.Status != "complete" && len(r.ResourceSelected) != 0 {
		return false
	}
	seen := map[string]bool{}
	for _, q := range r.Queries {
		if len(q) > 160 || len([]rune(q)) < 2 || q != strings.TrimSpace(q) || !utf8.ValidString(q) || strings.ContainsFunc(q, unicode.IsControl) || seen[q] {
			return false
		}
		seen[q] = true
	}
	for i, q := range r.Searches {
		if q.Query != r.Queries[i] || len(q.Entries) > 6 || (q.Status != "found" && q.Status != "empty") || (q.Status == "empty") != (len(q.Entries) == 0) {
			return false
		}
	}
	for i, q := range r.Connectors {
		if q.Query != r.Queries[i] || len(q.Definitions) > 6 || (q.Status != "found" && q.Status != "empty") || (q.Status == "empty") != (len(q.Definitions) == 0) {
			return false
		}
	}
	if r.Status != "queries_selected" && (len(r.Searches) != len(r.Queries) || len(r.Connectors) != len(r.Queries)) {
		return false
	}
	seen = map[string]bool{}
	for _, id := range r.Selected {
		if id == "" || seen[id] {
			return false
		}
		seen[id] = true
		found := false
		for _, q := range r.Searches {
			for _, entry := range q.Entries {
				found = found || entry.ID == id && entry.Status == "available"
			}
		}
		if !found {
			return false
		}
	}
	used := map[string]bool{}
	for i, doc := range r.Documents {
		use := r.Uses[i]
		if !slices.Contains(r.Selected, doc.ID) || used[doc.ID] || len(doc.Body) > skills.ResearchBodyLimit || doc.Status != "available" || doc.Scope != "instance" || !doc.Use.Equal(use) || use.ID != doc.ID || use.Version != doc.Version || use.Revision != doc.Revision || use.Scope != doc.Scope {
			return false
		}
		matched := false
		for _, q := range r.Searches {
			for _, entry := range q.Entries {
				matched = matched || entry == doc.ResearchEntry
			}
		}
		if !matched {
			return false
		}
		digest := sha256.Sum256([]byte(doc.Body))
		if !utf8.ValidString(doc.Body) || strings.ContainsRune(doc.Body, 0) || use.BodyDigest != hex.EncodeToString(digest[:]) {
			return false
		}
		if len(doc.ResourcePaths) > 100 || len(doc.Resources) != len(use.Resources) {
			return false
		}
		paths := map[string]bool{}
		for _, path := range doc.ResourcePaths {
			if paths[path] || !skills.ResearchMentionsResource(doc.Body, path) {
				return false
			}
			paths[path] = true
		}
		for j, resource := range doc.Resources {
			if r.Status != "resources_selected" && r.Status != "complete" {
				return false
			}
			if !resource.Valid() || resource.Use != use.Resources[j] || !paths[resource.Use.Path] || !slices.Contains(r.ResourceSelected, CapabilityResourceSelection{SkillID: doc.ID, Path: resource.Use.Path}) {
				return false
			}
		}
		used[doc.ID] = true
	}
	for _, item := range r.Unavailable {
		if !slices.Contains(r.Selected, item.ID) || used[item.ID] || item.Reason != "unavailable" {
			return false
		}
		used[item.ID] = true
	}
	resources := map[CapabilityResourceSelection]bool{}
	count, size := 0, 0
	for _, doc := range r.Documents {
		for _, resource := range doc.Resources {
			key := CapabilityResourceSelection{SkillID: doc.ID, Path: resource.Use.Path}
			if resources[key] {
				return false
			}
			resources[key] = true
			count++
			size += len(resource.Body)
		}
	}
	if count > skills.ResearchResourceCount || size > skills.ResearchResourceTotalLimit {
		return false
	}
	selected := map[CapabilityResourceSelection]bool{}
	for _, key := range r.ResourceSelected {
		if selected[key] {
			return false
		}
		selected[key] = true
		found := false
		for _, doc := range r.Documents {
			found = found || doc.ID == key.SkillID && slices.Contains(doc.ResourcePaths, key.Path)
		}
		if !found || r.Status == "complete" && !resources[key] {
			return false
		}
	}
	return (r.Status != "complete" && r.Status != "main_read" && r.Status != "resources_selected") || len(used) == len(r.Selected)
}
