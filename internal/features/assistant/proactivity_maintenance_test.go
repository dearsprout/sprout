package assistant

import (
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	ideaJob "github.com/dearsprout/sprout/internal/features/ideas/daily"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"

	"encoding/json"

	"testing"
)

func maintenanceShapeFixture(n int) ideaJob.ProactiveIdeaMaintenanceCheckpoint {
	cp := ideaJob.ProactiveIdeaMaintenanceCheckpoint{Version: 2}
	for i := 0; i < n; i++ {
		id := string(rune('a' + i))
		c := proactivitydata.IdeaMaintenanceCandidate{IdeaID: id, Key: id, Detail: ideasdata.Detail{Summary: ideasdata.Summary{ID: id}}}
		c.ContractDigest = proactivitydata.Digest(struct {
			Detail   ideasdata.Detail
			Sections map[string]string
			Build    *ideasdata.BuildSpec
		}{c.Detail, nil, nil})
		cp.Candidates = append(cp.Candidates, c)
	}
	return cp
}
func maintenanceShapeObservation() ideaJob.IdeaMaintenanceObservation {
	raw := json.RawMessage(`{"candidates":[]}`)
	return ideaJob.IdeaMaintenanceObservation{Input: raw, InputDigest: proactivitydata.Digest([]byte(raw)), InputBytes: len(raw), InputLimit: ideaJob.IdeaMaintenanceInputLimit, DecisionDone: true, ReviewDone: true}
}
func TestIdeaMaintenanceCheckpointShape(t *testing.T) {
	cp := maintenanceShapeFixture(4)
	if !cp.ValidShape() {
		t.Fatal("fresh invalid")
	}
	cp.Batches = append(cp.Batches, maintenanceShapeObservation())
	cp.Cursor = 3
	if !cp.ValidShape() {
		t.Fatal("first batch invalid")
	}
	cp.Batches = append(cp.Batches, maintenanceShapeObservation())
	cp.Cursor = 4
	cp.Done = true
	if !cp.ValidShape() {
		t.Fatal("completed invalid")
	}
	for _, mutate := range []func(*ideaJob.ProactiveIdeaMaintenanceCheckpoint){
		func(c *ideaJob.ProactiveIdeaMaintenanceCheckpoint) { c.Cursor = 0 },
		func(c *ideaJob.ProactiveIdeaMaintenanceCheckpoint) { c.Cursor = 2; c.Done = false },
		func(c *ideaJob.ProactiveIdeaMaintenanceCheckpoint) { c.Batches = c.Batches[:1] },
		func(c *ideaJob.ProactiveIdeaMaintenanceCheckpoint) { c.Batches[1].ReviewDone = false },
		func(c *ideaJob.ProactiveIdeaMaintenanceCheckpoint) { c.Batches[1].Input = json.RawMessage(`{}`) },
		func(c *ideaJob.ProactiveIdeaMaintenanceCheckpoint) {
			c.Results = []proactivitydata.IdeaMaintenanceResult{{Decision: proactivitydata.IdeaMaintenanceDecision{IdeaID: "wrong"}, Review: proactivitydata.IdeaMaintenanceReview{IdeaID: "wrong"}}}
		},
	} {
		raw, _ := json.Marshal(cp)
		var bad ideaJob.ProactiveIdeaMaintenanceCheckpoint
		_ = json.Unmarshal(raw, &bad)
		mutate(&bad)
		if bad.ValidShape() {
			t.Fatal("damaged checkpoint admitted", bad)
		}
	}
}
