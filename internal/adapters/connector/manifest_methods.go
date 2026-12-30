package connector

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/manifest"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	"gopkg.in/yaml.v3"
)

func (pkg *Package) addManifest(doc packageManifest) error {
	if doc.Version != 1 {
		return fmt.Errorf("unsupported version %d", doc.Version)
	}
	// The fixed UCP package uses a public descriptor ID distinct from the
	// internal commerce manifest name and is hidden in settings.
	ucpAlias := pkg.Definition.ID == "ucp" && doc.Connector == "shopify-ucp" &&
		doc.Metadata.VisibleInSettings != nil && !*doc.Metadata.VisibleInSettings
	if doc.Connector != pkg.Definition.ID && !ucpAlias {
		return errors.New("connector must match descriptor id")
	}
	if doc.CLI.Binary != "" && !manifest.ValidID.MatchString(doc.CLI.Binary) {
		return errors.New("cli.binary must be a single executable name")
	}
	if doc.CLI.Service != "" && !manifest.ValidID.MatchString(doc.CLI.Service) {
		return errors.New("cli.service must be a single name")
	}
	pkg.Executable, pkg.CLIService = doc.CLI.Binary, doc.CLI.Service
	if doc.Metadata.VisibleInSettings != nil {
		pkg.VisibleInSettings = *doc.Metadata.VisibleInSettings
	}
	switch doc.Auth.Kind {
	case 0:
		// Keep the descriptor default when no manifest auth is declared.
	case yaml.ScalarNode:
		if doc.Auth.Value != "none" {
			return errors.New("invalid auth declaration")
		}
		pkg.RequiresAuth = false
	case yaml.MappingNode:
		var auth struct {
			Required *bool `yaml:"required"`
		}
		if err := doc.Auth.Decode(&auth); err != nil {
			return fmt.Errorf("invalid auth declaration: %w", err)
		}
		if auth.Required != nil {
			pkg.RequiresAuth = *auth.Required
		}
	default:
		return errors.New("invalid auth declaration")
	}
	pkg.Definition.SupportsMultipleAccounts = pkg.RequiresAuth && doc.MultiAccount.Backend != ""
	if doc.Category != "" {
		if !manifest.ValidID.MatchString(doc.Category) {
			return errors.New("invalid category")
		}
		categoryTitles := map[string]string{
			"business": "商务", "health": "健康", "productivity": "效率", "social": "社交", "wallet": "钱包",
		}
		title := categoryTitles[doc.Category]
		if title == "" {
			title = doc.Category
		}
		pkg.Definition.Category = &connectorcontract.Category{ID: doc.Category, Title: title}
	}

	for _, sectionID := range slices.Sorted(maps.Keys(doc.Actions)) {
		section := doc.Actions[sectionID]
		if !manifest.ValidID.MatchString(sectionID) || strings.TrimSpace(section.Label) == "" ||
			!manifest.ValidPermission(section.Default) {
			return fmt.Errorf("invalid action section %q", sectionID)
		}
		for _, methodID := range slices.Sorted(maps.Keys(section.Methods)) {
			rule := section.Methods[methodID]
			if !manifest.ValidID.MatchString(methodID) || strings.TrimSpace(rule.Label) == "" {
				return fmt.Errorf("invalid method in section %q", sectionID)
			}
			if _, duplicate := pkg.Methods[methodID]; duplicate {
				return fmt.Errorf("multiple declarations of method %q", methodID)
			}
			permission := rule.Default
			if permission == "" {
				permission = section.Default
			}
			if !manifest.ValidPermission(permission) {
				return fmt.Errorf("invalid permission for method %q", methodID)
			}
			for _, scope := range rule.RequiredScopes {
				if scope == "" || strings.TrimSpace(scope) != scope || strings.ContainsFunc(scope, unicode.IsControl) {
					return fmt.Errorf("invalid scope for method %q", methodID)
				}
			}
			method := connectorcontract.Method{ID: methodID, Name: rule.Label, RequiredScopes: append([]string{}, rule.RequiredScopes...)}
			guard := rule.ResponseGuard
			if guard == "" {
				guard = section.ResponseGuard
			}
			pkg.Definition.Methods = append(pkg.Definition.Methods, method)
			pkg.Methods[methodID] = ManifestMethod{
				Method:         method,
				Section:        sectionID,
				SectionLabel:   section.Label,
				Permission:     permission,
				ApprovalPolicy: rule.ApprovalPolicy,
				ResponseGuard:  guard,
			}
		}
	}
	pkg.DataClassGovernors = make(map[string]string, len(doc.DataClasses))
	for _, name := range slices.Sorted(maps.Keys(doc.DataClasses)) {
		class := doc.DataClasses[name]
		_, declared := pkg.Methods[class.GovernedBy]
		if !manifest.ValidID.MatchString(name) || !declared || len(class.EmittedBy) == 0 {
			return fmt.Errorf("invalid data class %q", name)
		}
		pkg.DataClassGovernors[name] = class.GovernedBy
		for _, id := range class.EmittedBy {
			method, declared := pkg.Methods[id]
			if !declared {
				return fmt.Errorf("data class %q has an undeclared emitter", name)
			}
			if slices.Contains(method.DataClasses, name) {
				return fmt.Errorf("duplicate emitter for data class %q", name)
			}
			method.DataClasses = append(method.DataClasses, name)
			pkg.Methods[id] = method
		}
	}
	for command, mapped := range doc.Commands {
		if !manifest.ValidCommand(command) {
			return errors.New("invalid command key")
		}
		if mapped == nil {
			pkg.Commands[command] = ""
			continue
		}
		_, declaredMethod := pkg.Methods[*mapped]
		_, declaredSection := doc.Actions[*mapped]
		if !declaredMethod && !declaredSection {
			return fmt.Errorf("command %q maps to an undeclared action", command)
		}
		pkg.Commands[command] = *mapped
	}
	return nil
}
