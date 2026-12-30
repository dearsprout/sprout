package observer

import (
	"context"
	"slices"
	"strings"

	connector "github.com/dearsprout/sprout/internal/capabilities/connector"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	connectorsdata "github.com/dearsprout/sprout/internal/features/connectors/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
)

func ProactiveCapabilityResourcePrompt(ctx context.Context) string {
	return promptdata.Resolve(ctx, "proactivity/capability-resources")
}

// Only the observer sees these summaries. Tool execution and evidence checks
// always use the original registry, grants and checkpoint.
type ModelPacket struct {
	HostTools       []proactivitydata.ResearchTool `json:"hostTools,omitempty"`
	CapabilityPaths []connectorPath                `json:"capabilityPaths,omitempty"`
	Documents       []skills.ResearchDocument      `json:"documents,omitempty"`
	proactivitydata.Packet
	LocalReports   *localReports `json:"localReports,omitempty"`
	IdeaCategories []string      `json:"ideaCategories,omitempty"`
	IdeaIconNames  []string      `json:"ideaIconNames,omitempty"`
}

type connectorPath struct {
	ID                 string             `json:"id"`
	Name               string             `json:"name"`
	Description        string             `json:"description,omitempty"`
	Route              string             `json:"route,omitempty"`
	DriverConfigured   bool               `json:"driverConfigured"`
	BackgroundCallable bool               `json:"backgroundCallable"`
	Connection         string             `json:"connection,omitempty"`
	Access             string             `json:"access,omitempty"`
	Consent            string             `json:"consent,omitempty"`
	Methods            []connectorMethod  `json:"methods,omitempty"`
	Commands           []connectorCommand `json:"commands,omitempty"`
}

type connectorMethod struct {
	ID         string   `json:"id"`
	Name       string   `json:"name,omitempty"`
	Section    string   `json:"section,omitempty"`
	Scopes     []string `json:"requiredScopes,omitempty"`
	Permission string   `json:"defaultPermission,omitempty"`
	Policy     string   `json:"approvalPolicy,omitempty"`
}

type connectorCommand struct {
	Name       string   `json:"name"`
	Method     string   `json:"method,omitempty"`
	Scopes     []string `json:"requiredScopes,omitempty"`
	Permission string   `json:"defaultPermission,omitempty"`
}

func known(value string) string {
	if value == "unknown" {
		return ""
	}
	return value
}

// Tool prompts include invocation instructions. Discovery only needs the
// purpose. Keep the first sentence, marking any mid-sentence cut explicitly.
func purpose(s string) string {
	s = strings.TrimSpace(s)
	for i, r := range s {
		if r == '。' || r == '\n' || r == '；' || strings.HasPrefix(s[i:], ". ") {
			return s[:i]
		}
		if i >= 180 {
			return s[:i] + "…"
		}
	}
	return s
}

func connectorPaths(defs []connector.ResearchDefinition, host []proactivitydata.ResearchTool, detail bool) []connectorPath {
	route := slices.ContainsFunc(host, func(t proactivitydata.ResearchTool) bool { return t.Name == connectorsdata.InvokeConnector })
	var paths []connectorPath
	for _, d := range defs {
		row := connectorPath{ID: d.ID, Name: d.Name, Description: purpose(d.Description), DriverConfigured: d.DriverConfigured, Connection: known(d.Connection), Access: known(string(d.Access)), Consent: known(d.Consent)}
		if route && d.Registered && d.ExecutionPath != "none" {
			row.Route = known(d.ExecutionPath)
		}
		for _, m := range d.Methods {
			method := connectorMethod{ID: m.ID, Name: m.Name, Section: known(m.Section)}
			if detail {
				method.Scopes, method.Permission, method.Policy = m.RequiredScopes, known(m.DefaultPermission), known(m.ApprovalPolicy)
			}
			row.Methods = append(row.Methods, method)
		}
		if detail {
			for _, c := range d.Commands {
				row.Commands = append(row.Commands, connectorCommand{c.Name, c.Method, c.RequiredScopes, known(c.DefaultPermission)})
			}
		}
		paths = append(paths, row)
	}
	return paths
}

func matchedConnectors(research *proactivitydata.CapabilityResearch) []connector.ResearchDefinition {
	var defs []connector.ResearchDefinition
	seen := map[string]bool{}
	if research != nil {
		for _, search := range research.Connectors {
			for _, d := range search.Definitions {
				if !seen[d.ID] {
					seen[d.ID] = true
					defs = append(defs, d)
				}
			}
		}
	}
	return defs
}

// Choosers have no use for draft history, build contracts or full catalogs.
func choiceContext(p proactivitydata.Packet) proactivitydata.Packet {
	p = proactivity.ModelPacket(p)
	p.Apps, p.FollowupGuidance = nil, ""
	p.ConnectorDefinitions, p.CapabilityResearch, p.Capabilities = nil, nil, nil
	p.History, p.Ideas, p.IdeaHistory, p.IdeaFeedback = nil, nil, nil, nil
	return p
}

func (r *Service) ModelInput(ctx context.Context, p proactivitydata.Packet, reports *localReports) ModelPacket {
	host := slices.Clone(r.Tools.ResearchInventory(ctx))
	for i := range host {
		host[i].Description = purpose(host[i].Description)
	}
	packet := ModelPacket{HostTools: host, Packet: proactivity.ModelPacket(p), LocalReports: reports}
	packet.ConnectorDefinitions, packet.CapabilityResearch = nil, nil
	if r.roleName() != proactivitydata.WorkKind {
		packet.Apps, packet.FollowupGuidance = nil, ""
	}
	if cr := p.CapabilityResearch; cr != nil {
		packet.CapabilityPaths = connectorPaths(matchedConnectors(cr), host, true)
		packet.Documents = cr.Documents
	}
	return packet
}
