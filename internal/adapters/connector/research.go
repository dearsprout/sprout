package connector

import (
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
)

import (
	"maps"
	"slices"
	"strings"
)

// ResearchDefinition describes registration and configured execution plumbing,
// not live account connectivity, granted access or permission to act. In
// particular, DriverConfigured is not an executable/healthy/authorized claim.
// This deliberately excludes account identities, configuration values, paths,
// credentials and Status callbacks from the research projection.

// ResearchCommand preserves declared mappings, including explicit unmapped
// commands (empty Method and unknown DefaultPermission). Nothing in this
// descriptor asserts that a configured driver supports a particular command.

// ResearchDefinitions is a metadata-only, deterministic, deeply copied view of
// the immutable catalog. It performs no I/O and never invokes Status, account
// lookup, permission lookup, executable validation or driver dispatch. Live
// connectivity, access and consent remain unknown even when a driver exists.
func (c *Catalog) ResearchDefinitions(hasPhone bool) []connectorcontract.ResearchDefinition {
	result := []connectorcontract.ResearchDefinition{}
	if c == nil {
		return result
	}
	for _, entry := range c.entriesFor(hasPhone) {
		row := connectorcontract.ResearchDefinition{
			ID: entry.Definition.ID, Name: entry.Definition.Name, Description: entry.Definition.Description,
			Registered: true, ExecutionPath: "none", Connection: "unknown", Access: connectorcontract.Unknown, Consent: "unknown",
			Methods: []connectorcontract.ResearchMethod{}, Commands: []connectorcontract.ResearchCommand{},
		}
		binding := entry.binding
		if binding != nil {
			row.ExecutionPath = "package_driver"
			row.DriverConfigured = binding.executor != ""
			if binding.local != nil {
				row.ExecutionPath, row.DriverConfigured = "builtin", true
			}
		}
		for _, method := range entry.Definition.Methods {
			value := connectorcontract.ResearchMethod{ID: method.ID, Name: method.Name,
				RequiredScopes: append([]string{}, method.RequiredScopes...), DefaultPermission: "unknown"}
			if binding != nil {
				if declared, ok := binding.pkg.Methods[method.ID]; ok {
					value.Section, value.DefaultPermission, value.ApprovalPolicy = declared.Section, researchPermission(declared.Permission), declared.ApprovalPolicy
				}
			}
			row.Methods = append(row.Methods, value)
		}
		slices.SortFunc(row.Methods, func(a, b connectorcontract.ResearchMethod) int { return strings.Compare(a.ID, b.ID) })
		if binding != nil {
			for _, name := range slices.Sorted(maps.Keys(binding.pkg.Commands)) {
				id := binding.pkg.Commands[name]
				value := connectorcontract.ResearchCommand{Name: name, Method: id, RequiredScopes: []string{}, DefaultPermission: "unknown"}
				if method, ok := binding.pkg.Methods[id]; ok && id != "" {
					value.RequiredScopes = append([]string{}, method.RequiredScopes...)
					value.DefaultPermission = researchPermission(method.Permission)
				}
				row.Commands = append(row.Commands, value)
			}
		}
		result = append(result, row)
	}
	slices.SortFunc(result, func(a, b connectorcontract.ResearchDefinition) int { return strings.Compare(a.ID, b.ID) })
	return result
}

func researchPermission(value string) string {
	switch value {
	case "allow", "ask", "deny":
		return value
	default:
		return "unknown"
	}
}
