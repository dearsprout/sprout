package proactivity

import (
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"

	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	"testing"
)

func resourceCapabilityFixture() *proactivitydata.CapabilityResearch {
	r := completeResearchFixture()
	r.Version = proactivitydata.CapabilityResearchVersion
	r.Documents[0].Body = "Read `notes.md`."
	hash := sha256.Sum256([]byte(r.Documents[0].Body))
	r.Documents[0].Use.BodyDigest = hex.EncodeToString(hash[:])
	r.Documents[0].ResourcePaths = []string{"notes.md"}
	hash = sha256.Sum256([]byte("resource"))
	use := skills.ResearchResourceUse{Path: "notes.md", Digest: hex.EncodeToString(hash[:]), BodyDigest: hex.EncodeToString(hash[:]), Bytes: 8, Mode: 0600}
	r.Documents[0].Resources = []skills.ResearchResourceDocument{{Body: "resource", Use: use}}
	r.Documents[0].Use.Resources = []skills.ResearchResourceUse{use}
	r.Uses[0] = r.Documents[0].Use
	r.ResourceSelected = []proactivitydata.CapabilityResourceSelection{{SkillID: "guide", Path: "notes.md"}}
	return r
}
func TestCapabilityResourcesValidateSerializedEvidenceAndStages(t *testing.T) {
	original := resourceCapabilityFixture()
	if !original.Valid("one") {
		t.Fatal("valid resource fixture rejected")
	}
	mutations := map[string]func(*proactivitydata.CapabilityResearch){
		"forged_body":         func(r *proactivitydata.CapabilityResearch) { r.Documents[0].Resources[0].Body = "modified" },
		"forged_digest":       func(r *proactivitydata.CapabilityResearch) { r.Documents[0].Resources[0].Use.Digest = "forged" },
		"missing_use":         func(r *proactivitydata.CapabilityResearch) { r.Uses[0].Resources = nil },
		"missing_selection":   func(r *proactivitydata.CapabilityResearch) { r.ResourceSelected = nil },
		"unmentioned":         func(r *proactivitydata.CapabilityResearch) { r.Documents[0].ResourcePaths = []string{"unmentioned.md"} },
		"unselected_document": func(r *proactivitydata.CapabilityResearch) { r.ResourceSelected[0].SkillID = "other" },
		"duplicate": func(r *proactivitydata.CapabilityResearch) {
			r.ResourceSelected = append(r.ResourceSelected, r.ResourceSelected[0])
		},
		"wrong_stage":     func(r *proactivitydata.CapabilityResearch) { r.Status = "selected" },
		"legacy_resource": func(r *proactivitydata.CapabilityResearch) { r.Version = 1 },
		"invalid_truncation": func(r *proactivitydata.CapabilityResearch) {
			r.Documents[0].Resources[0].Use.Truncated = true
			r.Documents[0].Use.Resources[0].Truncated = true
			r.Uses[0].Resources[0].Truncated = true
		},
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			raw, _ := json.Marshal(original)
			var r proactivitydata.CapabilityResearch
			if err := json.Unmarshal(raw, &r); err != nil {
				t.Fatal(err)
			}
			mutate(&r)
			if r.Valid("one") {
				t.Fatal("invalid checkpoint accepted")
			}
		})
	}
	// A durable resource selection may precede every read, but completion may not.
	partial := resourceCapabilityFixture()
	partial.Status = "resources_selected"
	partial.Documents[0].Resources = nil
	partial.Documents[0].Use.Resources = nil
	partial.Uses[0].Resources = nil
	if !partial.Valid("one") {
		t.Fatal("cannot resume persisted selection")
	}
	partial.Status = "complete"
	if partial.Valid("one") {
		t.Fatal("completion without selected evidence")
	}
	legacy := completeResearchFixture()
	legacy.Version = 1
	if legacy.Valid("one") {
		t.Fatal("historical capability research accepted")
	}
}
