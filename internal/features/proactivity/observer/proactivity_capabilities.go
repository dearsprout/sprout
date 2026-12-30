package observer

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	"github.com/dearsprout/sprout/internal/features/proactivity"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func ProactiveCapabilityQueryPrompt(ctx context.Context) string {
	return promptdata.Resolve(ctx, "proactivity/capability-query")
}

func ProactiveCapabilityReadPrompt(ctx context.Context) string {
	return promptdata.Resolve(ctx, "proactivity/capability-read")
}

// prepareProactiveCapabilities checkpoints selection and every main-document
// read. A resumed pass reuses the same query/results and validates all consumed
// content before returning it to any later model stage.
func (r *Service) PrepareProactiveCapabilities(ctx context.Context, work workdata.Work, packet proactivitydata.Packet, research **proactivitydata.CapabilityResearch, save func() error) error {
	if research == nil || work.SessionID == "" || packet.SessionID != work.SessionID {
		return recorderr.ErrInvalid
	}
	checkEvidence := func() error {
		current := packet
		current.CapabilityResearch = *research
		return r.ValidateEvidence(ctx, work, current)
	}
	if err := checkEvidence(); err != nil {
		return err
	}

	if *research != nil {
		if err := r.ValidateProactiveCapabilities(ctx, work.SessionID, *research); err != nil {
			return err
		}
	}
	if *research == nil {
		inventory, err := r.Skills.ResearchInventory(ctx)
		if err != nil {
			return err
		}
		found := &proactivitydata.CapabilityResearch{Version: proactivitydata.CapabilityResearchVersion, SessionID: work.SessionID, Status: "queries_selected", Queries: []string{}, Searches: []skills.ResearchSearch{}, Connectors: []proactivitydata.CapabilityConnectorSearch{}, Documents: []skills.ResearchDocument{}, Inventory: inventory}
		if len(inventory) > 0 || len(packet.ConnectorDefinitions) > 0 {
			var selected struct {
				Queries []string `json:"queries"`
			}
			input := struct {
				Skills []skills.ResearchEntry `json:"skillInventory"`
				Paths  []connectorPath        `json:"capabilityPaths,omitempty"`
				Packet proactivitydata.Packet `json:"packet"`
			}{inventory, connectorPaths(packet.ConnectorDefinitions, nil, false), choiceContext(packet)}
			if err = r.GenerateJSON(r.Stage(ctx, "capability-query"), work.Model, ProactiveCapabilityQueryPrompt(ctx), input, &selected); err != nil {
				return err
			}
			if err = checkEvidence(); err != nil {
				return err
			}
			if len(selected.Queries) > 3 {
				return recorderr.ErrInvalid
			}
			seen := map[string]bool{}
			for _, query := range selected.Queries {
				if !utf8.ValidString(query) || strings.TrimSpace(query) != query || len([]rune(query)) < 2 || len(query) > 160 || strings.ContainsFunc(query, unicode.IsControl) || seen[query] {
					return recorderr.ErrInvalid
				}
				seen[query] = true
				found.Queries = append(found.Queries, query)
			}
		}
		*research = found
		if err := save(); err != nil {
			return err
		}
	}
	result := *research
	if result.Status == "queries_selected" {
		for len(result.Searches) < len(result.Queries) {
			if err := ctx.Err(); err != nil {
				return err
			}
			query := result.Queries[len(result.Searches)]
			search, err := r.Skills.ResearchSearch(ctx, query)
			if err != nil {
				return err
			}
			result.Searches = append(result.Searches, search)
			result.Connectors = append(result.Connectors, proactivity.SearchConnectorCapabilities(packet.ConnectorDefinitions, query))
			if err = save(); err != nil {
				return err
			}
		}
		result.Status = "searched"
		if err := save(); err != nil {
			return err
		}
	}
	if result.Status == "searched" {
		available := map[string]bool{}
		for _, search := range result.Searches {
			for _, entry := range search.Entries {
				if entry.Status == "available" {
					available[entry.ID] = true
				}
			}
		}
		if len(available) > 0 {
			var selected struct {
				SkillIDs []string `json:"skillIds"`
			}
			input := struct {
				Searches []skills.ResearchSearch `json:"skillSearches"`
				Paths    []connectorPath         `json:"capabilityPaths,omitempty"`
				Packet   proactivitydata.Packet  `json:"packet"`
			}{result.Searches, connectorPaths(matchedConnectors(result), r.Tools.ResearchInventory(ctx), true), choiceContext(packet)}
			if err := checkEvidence(); err != nil {
				return err
			}
			if err := r.GenerateJSON(r.Stage(ctx, "capability-read"), work.Model, ProactiveCapabilityReadPrompt(ctx), input, &selected); err != nil {
				return err
			}
			if err := checkEvidence(); err != nil {
				return err
			}
			if len(selected.SkillIDs) > 3 {
				return recorderr.ErrInvalid
			}
			seen := map[string]bool{}
			for _, id := range selected.SkillIDs {
				if !available[id] || seen[id] {
					return recorderr.ErrInvalid
				}
				seen[id] = true
			}
			result.Selected = slices.Clone(selected.SkillIDs)
		}
		result.Status = "selected"
		if err := save(); err != nil {
			return err
		}
	}
	if result.Status == "selected" {
		for _, id := range result.Selected {
			completed := false
			for _, doc := range result.Documents {
				completed = completed || doc.ID == id
			}
			for _, item := range result.Unavailable {
				completed = completed || item.ID == id
			}
			if completed {
				continue
			}
			doc, err := r.Skills.ResearchRead(ctx, id)
			switch {
			case errors.Is(err, skills.ErrUnavailable) || errors.Is(err, recorderr.ErrNotFound):
				result.Unavailable = append(result.Unavailable, proactivitydata.CapabilityUnavailable{ID: id, Reason: "unavailable"})
			case err != nil:
				return err
			default:
				// A metadata revision selected by the model must still name the same
				// instructions and instance policy when its body is admitted.
				same := false
				for _, search := range result.Searches {
					for _, entry := range search.Entries {
						same = same || entry.ID == id && entry.Version == doc.Version && entry.Revision == doc.Revision && entry.Scope == doc.Scope
					}
				}
				if !same {
					return skills.ErrUnavailable
				}
				result.Documents = append(result.Documents, doc)
				result.Uses = append(result.Uses, doc.Use)
			}
			if err = r.ValidateProactiveCapabilities(ctx, work.SessionID, result); err != nil {
				return err
			}
			if err = save(); err != nil {
				return err
			}
		}
		result.Status = "main_read"
		if err := save(); err != nil {
			return err
		}
	}
	if result.Status == "main_read" {
		hasPaths := false
		for _, doc := range result.Documents {
			hasPaths = hasPaths || len(doc.ResourcePaths) > 0
		}
		if hasPaths {
			var selected struct {
				Resources []proactivitydata.CapabilityResourceSelection `json:"resources"`
			}
			current := ModelPacket{Documents: result.Documents, Packet: choiceContext(packet), CapabilityPaths: connectorPaths(matchedConnectors(result), r.Tools.ResearchInventory(ctx), true)}
			if err := checkEvidence(); err != nil {
				return err
			}
			if err := r.GenerateJSON(r.Stage(ctx, "capability-resources"), work.Model, ProactiveCapabilityResourcePrompt(ctx), current, &selected); err != nil {
				return err
			}
			if err := checkEvidence(); err != nil {
				return err
			}
			if len(selected.Resources) > skills.ResearchResourceCount {
				return recorderr.ErrInvalid
			}
			seen := map[proactivitydata.CapabilityResourceSelection]bool{}
			for _, key := range selected.Resources {
				found := false
				for _, doc := range result.Documents {
					found = found || doc.ID == key.SkillID && slices.Contains(doc.ResourcePaths, key.Path)
				}
				if !found || seen[key] {
					return recorderr.ErrInvalid
				}
				seen[key] = true
			}
			result.ResourceSelected = slices.Clone(selected.Resources)
		}
		result.Status = "resources_selected"
		if err := save(); err != nil {
			return err
		}
	}
	if result.Status == "resources_selected" {
		for _, key := range result.ResourceSelected {
			for i := range result.Documents {
				doc := &result.Documents[i]
				if doc.ID != key.SkillID {
					continue
				}
				completed := false
				for _, resource := range doc.Resources {
					completed = completed || resource.Use.Path == key.Path
				}
				if completed {
					continue
				}
				if err := checkEvidence(); err != nil {
					return err
				}
				resource, use, err := r.Skills.ResearchReadResource(ctx, doc.Use, key.Path)
				if err != nil {
					return err
				}
				doc.Resources = append(doc.Resources, resource)
				doc.Use, result.Uses[i] = use, use
				if err = r.ValidateProactiveCapabilities(ctx, work.SessionID, result); err != nil {
					return err
				}
				if err = save(); err != nil {
					return err
				}
			}
		}
		result.Status = "complete"
		if err := save(); err != nil {
			return err
		}
	}
	return r.ValidateProactiveCapabilities(ctx, work.SessionID, result)
}

func (r *Service) ValidateProactiveCapabilities(ctx context.Context, sessionID string, research *proactivitydata.CapabilityResearch) error {
	if research == nil {
		return nil
	}
	if !research.Valid(sessionID) {
		return recorderr.ErrConflict
	}
	return r.Skills.CheckResearchUses(ctx, research.Uses)
}
