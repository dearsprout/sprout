package assistant

import (
	"context"
	"encoding/json"
	ideaJob "github.com/dearsprout/sprout/internal/features/ideas/daily"
	"reflect"
	"strings"
	"testing"

	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
)

func TestProactiveModelReceivesRegisteredInventoryWithoutAuthority(t *testing.T) {
	packet, proposal, selection, work := proactivePipelineFixture()

	before := proactivitydata.Digest(packet)
	store := &proactivePipelineStore{packet: packet, paired: true}
	var want []proactivitydata.ResearchTool
	stages := map[string]int{}
	runtime := legacyProactivityRuntime(t, func(system, body string) string {
		var input struct {
			HostTools []proactivitydata.ResearchTool
			Packet    struct {
				HostTools []proactivitydata.ResearchTool
			}
		}
		if err := json.Unmarshal([]byte(body), &input); err != nil {
			t.Error(err)
		}
		actual := input.HostTools
		stage := "prepare"
		if system == ideaJob.ProactiveDailySelectPrompt(context.Background()) {
			actual, stage = input.Packet.HostTools, "select"
		}
		if strings.HasPrefix(system, ideaJob.ProactiveIdeaPreparePrompt(t.Context())) {
			stage = "ideas"
		}
		stages[stage]++
		if len(actual) != len(want) || len(actual) == 0 || strings.Contains(body, `"approvalBoundary"`) {
			t.Fatal("missing or duplicate inventory")
		}
		seen := map[string]bool{}
		for i, item := range actual {
			if seen[item.Name] || item.Description == "" || !strings.HasPrefix(want[i].Description, strings.TrimSuffix(item.Description, "…")) {
				t.Fatal("missing purpose or duplicate", item.Name)
			}
			seen[item.Name] = true
			item.Description = want[i].Description
			if !reflect.DeepEqual(item, want[i]) {
				t.Fatal("registered effect or restrictions changed", item.Name)
			}
		}
		if !strings.Contains(system, "绝不等于已经批准或授权") {
			t.Error("inventory was not bounded by execution/authorization contract")
		}
		for _, item := range actual {
			if item.BackgroundCallable {
				t.Errorf("registered %s became background executable", item.Name)
			}
		}
		if stage == "select" {
			return proactiveJSON(t, selection)
		}
		return proactiveJSON(t, proposal)
	})
	// The normal fixture registry uses a nil embedded Store for unimplemented
	// operations: invoking its handlers would fail. Discovery only reads specs.
	want = runtime.tools.ResearchInventory(t.Context())
	runtime.store = store
	if err := runPair(t, runtime, store, work); err != nil {
		t.Fatal(err)
	}
	if stages["ideas"] != 1 || stages["prepare"] != 1 || stages["select"] != 1 || store.outputApplications != 1 {
		t.Fatalf("wrong stages: %v", stages)
	}
	if proactivitydata.Digest(packet) != before {
		t.Fatal("inventory mutated durable packet")
	}
}
