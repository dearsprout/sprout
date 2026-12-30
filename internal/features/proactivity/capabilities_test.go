package proactivity

import (
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"

	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"

	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	"testing"
)

func completeResearchFixture() *proactivitydata.CapabilityResearch {
	hash := sha256.Sum256([]byte("read guide only"))
	use := skills.ResearchUse{ID: "guide", Version: "v1", Revision: 3, Scope: "instance", BodyDigest: hex.EncodeToString(hash[:])}
	entry := skills.ResearchEntry{ID: "guide", Name: "Guide", Version: "v1", Revision: 3, Scope: "instance", Status: "available"}
	return &proactivitydata.CapabilityResearch{Version: proactivitydata.CapabilityResearchVersion, SessionID: "one", Status: "complete", Queries: []string{"guide"}, Searches: []skills.ResearchSearch{{Query: "guide", Status: "found", Entries: []skills.ResearchEntry{entry}}}, Connectors: []proactivitydata.CapabilityConnectorSearch{{Query: "guide", Status: "empty", Definitions: []connectorcontract.ResearchDefinition{}}}, Selected: []string{"guide"}, Documents: []skills.ResearchDocument{{ResearchEntry: entry, Body: "read guide only", Use: use}}, Uses: []skills.ResearchUse{use}}
}
func TestCapabilityResearchValidBindsSessionBodyAndSelectedMetadata(t *testing.T) {
	original := completeResearchFixture()
	if !original.Valid("one") {
		t.Fatal("fixture invalid")
	}
	for name, mutate := range map[string]func(*proactivitydata.CapabilityResearch){"session": func(r *proactivitydata.CapabilityResearch) { r.SessionID = "two" }, "body": func(r *proactivitydata.CapabilityResearch) { r.Documents[0].Body = "changed" }, "metadata": func(r *proactivitydata.CapabilityResearch) { r.Documents[0].Name = "New promise" }, "scope": func(r *proactivitydata.CapabilityResearch) { r.Uses[0].Scope = "workspace:two" }, "missing": func(r *proactivitydata.CapabilityResearch) { r.Documents = nil; r.Uses = nil }, "mixed_stage": func(r *proactivitydata.CapabilityResearch) { r.Status = "searched" }, "duplicate": func(r *proactivitydata.CapabilityResearch) { r.Selected = append(r.Selected, "guide") }, "fake_empty": func(r *proactivitydata.CapabilityResearch) { r.Searches[0].Status = "empty" }, "partial_queries": func(r *proactivitydata.CapabilityResearch) { r.Queries = append(r.Queries, "other") }} {
		t.Run(name, func(t *testing.T) {
			raw, _ := json.Marshal(original)
			var copy proactivitydata.CapabilityResearch
			if err := json.Unmarshal(raw, &copy); err != nil {
				t.Fatal(err)
			}
			mutate(&copy)
			if copy.Valid("one") {
				t.Fatal("invalid research accepted")
			}
		})
	}
}
func TestCapabilityConnectorSearchPreservesUnknownAuthorization(t *testing.T) {
	definitions := []connectorcontract.ResearchDefinition{{ID: "mail", Registered: true, DriverConfigured: true, Connection: "unknown", Consent: "unknown", Access: connectorcontract.Unknown, Methods: []connectorcontract.ResearchMethod{{ID: "send", Name: "Send a message", RequiredScopes: []string{"mail.send"}, DefaultPermission: "ask"}}}}
	result := SearchConnectorCapabilities(definitions, "send")
	if result.Status != "found" || len(result.Definitions) != 1 || result.Definitions[0].Connection != "unknown" || result.Definitions[0].Consent != "unknown" || result.Definitions[0].Methods[0].RequiredScopes[0] != "mail.send" {
		t.Fatal("research invented or lost capability evidence", result)
	}
	if SearchConnectorCapabilities(definitions, "calendar").Status != "empty" {
		t.Fatal("unmatched query produced a capability")
	}
}
