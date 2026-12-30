package observer

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	connector "github.com/dearsprout/sprout/internal/capabilities/connector"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	connectorsdata "github.com/dearsprout/sprout/internal/features/connectors/contract"
	data "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

type inventoryFixture []data.ResearchTool

func (i inventoryFixture) ResearchInventory(context.Context) []data.ResearchTool { return i }

func TestCapabilityPathsRespectDeclaredEffectsAndSelections(t *testing.T) {
	tools := inventoryFixture{{Name: connectorsdata.InvokeConnector, Description: "调用已登记的命令。调用参数细节", Effect: "may_change_state", ForegroundOnly: true, ApprovalHandler: true, InstallationRequired: true}}
	d := connector.ResearchDefinition{ID: "mail", Name: "Mail", Registered: true, DriverConfigured: true, ExecutionPath: "package_driver", Connection: "unknown", Access: connector.Unknown, Consent: "unknown",
		Methods:  []connector.ResearchMethod{{ID: "send_misleading", Section: "read", DefaultPermission: "allow"}, {ID: "read_misleading", Section: "write", DefaultPermission: "ask", RequiredScopes: []string{"mail.send"}}, {ID: "unclassified", Section: "unknown"}},
		Commands: []connector.ResearchCommand{{Name: "send-mapped", Method: "read_misleading", DefaultPermission: "ask"}, {Name: "unmapped", DefaultPermission: "unknown"}}}
	hit := data.CapabilityConnectorSearch{Definitions: []connector.ResearchDefinition{d}}
	p := data.Packet{SessionID: "moving", ConnectorDefinitions: []connector.ResearchDefinition{d, {ID: "unused"}}, CapabilityResearch: &data.CapabilityResearch{Connectors: []data.CapabilityConnectorSearch{hit, hit}, Inventory: []skills.ResearchEntry{{ID: "unselected"}}, Documents: []skills.ResearchDocument{{Body: "selected body"}}}}
	before := data.Digest(p)
	r := Service{Tools: tools}
	m := r.ModelInput(t.Context(), p, nil)
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	if !strings.HasPrefix(body, `{"hostTools"`) || strings.Contains(body, `"unknown"`) || strings.Contains(body, "unselected") || strings.Contains(body, "unused") || strings.Count(body, "selected body") != 1 || strings.Count(body, connectorsdata.InvokeConnector) != 1 || strings.Contains(body, "调用参数细节") || len(m.CapabilityPaths) != 1 {
		t.Fatal(body)
	}
	path := m.CapabilityPaths[0]
	if path.BackgroundCallable || path.Route != "package_driver" || path.Methods[0].Section != "read" || path.Methods[1].Section != "write" || path.Methods[1].Permission != "ask" || path.Methods[1].Scopes[0] != "mail.send" || path.Methods[2].Section != "" || path.Commands[0].Method != "read_misleading" || path.Commands[1].Method != "" || connectorPaths(hit.Definitions, nil, true)[0].Route != "" {
		t.Fatal(path)
	}
	if data.Digest(p) != before || !strings.Contains(tools[0].Description, "调用参数细节") {
		t.Fatal("mutated host evidence")
	}
	if c := choiceContext(p); c.CapabilityResearch != nil || c.ConnectorDefinitions != nil || c.Capabilities != nil {
		t.Fatal("chooser received extra inventory")
	}
}
