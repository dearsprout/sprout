package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/adapters/connector/remote"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
)

func packageDataClassAdapters(raw string, packages []Package) (map[string][]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	invalid := errors.New("invalid connector data class adapters")
	var adapters map[string][]string
	if len(raw) > 64<<10 || json.Unmarshal([]byte(raw), &adapters) != nil || adapters == nil {
		return nil, invalid
	}
	for id, classes := range adapters {
		index := slices.IndexFunc(packages, func(pkg Package) bool {
			return pkg.Definition.ID == id && pkg.VisibleInSettings
		})
		if index < 0 || len(classes) == 0 {
			return nil, invalid
		}
		slices.Sort(classes)
		for i, name := range classes {
			if packages[index].DataClassGovernors[name] == "" || (i > 0 && classes[i-1] == name) {
				return nil, invalid
			}
		}
	}
	return adapters, nil
}

func (pkg Package) methodDataClasses(method ManifestMethod) map[string]string {
	if len(method.DataClasses) == 0 {
		return nil
	}
	classifiers := make(map[string]string, len(method.DataClasses))
	for _, class := range method.DataClasses {
		classifiers[class] = pkg.DataClassGovernors[class]
	}
	return classifiers
}

func (b *packageBinding) checkDataClassAdapter(method ManifestMethod) error {
	for _, name := range method.DataClasses {
		if b.pkg.DataClassGovernors[name] == "" || !slices.Contains(b.dataClassAdapter, name) {
			return connectorcontract.ErrResponsePolicyUnavailable
		}
	}
	return nil
}

func (b *packageBinding) planDataClassExclusions(ctx context.Context, method ManifestMethod, account string, tree connectorcontract.MethodPermissionSnapshot) ([]string, error) {
	if len(method.DataClasses) == 0 {
		return nil, nil
	}
	if b.gateway == nil || b.executor == "" ||
		(b.pkg.Definition.ManagementKind == connectorcontract.Auth && account == "") {
		return nil, connectorcontract.ErrResponsePolicyUnavailable
	}
	scopeAccount := ""
	if b.pkg.Definition.SupportsMultipleAccounts {
		scopeAccount = account
	}
	allowed := make(map[string]bool)
	var exclusions []string
	for _, class := range method.DataClasses {
		governor := b.pkg.Methods[b.pkg.DataClassGovernors[class]]
		if governor.ID == "" {
			return nil, connectorcontract.ErrResponsePolicyUnavailable
		}
		expose, checked := allowed[governor.ID]
		if !checked {
			mode, err := tree.MethodMode(governor.ID)
			if err != nil {
				return nil, err
			}
			if mode == "allow" && governor.ApprovalPolicy == "" {
				access, err := b.gateway.Access(ctx, b.pkg.Definition.ID, governor.Method, scopeAccount)
				if err != nil {
					return nil, err
				}
				expose = remote.AccessAllowed(access, governor.Method, account)
			}
			allowed[governor.ID] = expose
		}
		if !expose {
			if !slices.Contains(b.dataClassAdapter, class) {
				return nil, connectorcontract.ErrResponsePolicyUnavailable
			}
			exclusions = append(exclusions, class)
		}
	}
	slices.Sort(exclusions)
	return exclusions, nil
}

func (b *packageBinding) recheckDataClassResponse(ctx context.Context, input packageCommand) error {
	method := b.pkg.Methods[input.Method]
	if len(method.DataClasses) == 0 {
		return nil
	}
	// The gateway exposes separate mode and scope lookups. Recheck immediately
	// before disclosure and require the very same account used by the driver.
	tree, err := b.gateway.ReadMethodPermissions(ctx, input.Connector)
	if err != nil {
		return connectorcontract.ErrResponseWithheld
	}
	mode, err := tree.InvocationMode(method.ID, method.Permission, input.ignoreOverrides)
	if err != nil || mode == "deny" || ((input.Sync != nil || input.permissionMode == "allow") && mode != "allow") {
		return connectorcontract.ErrResponseWithheld
	}
	scopeAccount := ""
	if b.pkg.Definition.SupportsMultipleAccounts {
		scopeAccount = input.AccountID
		accounts, err := b.gateway.Accounts(ctx, input.Connector)
		selected, present := selectAccount(accounts, scopeAccount)
		if err != nil || !present || selected.NeedsReauth {
			return connectorcontract.ErrResponseWithheld
		}
	}
	access, err := b.gateway.Access(ctx, input.Connector, method.Method, scopeAccount)
	if err != nil || !remote.AccessAllowed(access, method.Method, input.AccountID) {
		return connectorcontract.ErrResponseWithheld
	}
	exclusions, err := b.planDataClassExclusions(ctx, method, input.AccountID, tree)
	if err != nil {
		return connectorcontract.ErrResponseWithheld
	}
	for _, name := range exclusions {
		if !slices.Contains(input.DataClassExclusions, name) {
			return connectorcontract.ErrResponseWithheld
		}
	}
	return nil
}

func readDataClassResult(raw json.RawMessage, expected []string) (json.RawMessage, error) {
	if len(expected) == 0 {
		return raw, nil
	}
	if !utf8.Valid(raw) {
		return nil, connectorcontract.ErrResponseWithheld
	}
	var exclusions []string
	var result json.RawMessage
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if start, err := decoder.Token(); err != nil || start != json.Delim('{') {
		return nil, connectorcontract.ErrResponseWithheld
	}
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return nil, connectorcontract.ErrResponseWithheld
		}
		switch key {
		case "applied_data_class_exclusions":
			if exclusions != nil || decoder.Decode(&exclusions) != nil || exclusions == nil {
				return nil, connectorcontract.ErrResponseWithheld
			}
		case "result":
			if result != nil || decoder.Decode(&result) != nil {
				return nil, connectorcontract.ErrResponseWithheld
			}
		default:
			return nil, connectorcontract.ErrResponseWithheld
		}
	}
	var trailing json.RawMessage
	if end, err := decoder.Token(); err != nil || end != json.Delim('}') ||
		!errors.Is(decoder.Decode(&trailing), io.EOF) || len(result) == 0 || bytes.Equal(result, []byte("null")) {
		return nil, connectorcontract.ErrResponseWithheld
	}
	slices.Sort(exclusions)
	if !slices.Equal(exclusions, expected) {
		return nil, connectorcontract.ErrResponseWithheld
	}
	return result, nil
}
