package tools

import (
	"context"
	"testing"

	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	"github.com/dearsprout/sprout/internal/features/tool/dispatch"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

func TestResearchInventoryReportsActualSurfaceWithoutCallingIt(t *testing.T) {
	r := &Registry{Dispatcher: dispatch.New()}
	for _, name := range []string{"read.actual", "write.actual", artifactsdata.GenerateArtifactImage, artifactsdata.GenerateArtifactVideo} {
		policy := tooldata.Use(tooldata.Change, tooldata.Root, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "test", tooldata.Generic, tooldata.NoActivity))
		switch name {
		case "read.actual":
			policy.Mode = tooldata.Serial
		case "write.actual":
			policy.Scope = tooldata.Installed
		case artifactsdata.GenerateArtifactImage:
			policy.Provider = tooldata.Image
		case artifactsdata.GenerateArtifactVideo:
			policy.Provider = tooldata.Video
		}
		r.Add(name, "discovery/instructions", policy, nil, func(context.Context, assistantdata.Invocation, rttool.Arguments) (any, error) {
			t.Fatal("inventory called a handler")
			return nil, nil
		})
	}
	got := r.ResearchInventory(t.Context())
	if len(got) != 4 || got[0].Effect != "read" || got[1].Effect != "may_change_state" || !got[1].ForegroundOnly || !got[1].InstallationRequired || got[2].Availability != "not_configured" {
		t.Fatalf("false capability claim: %+v", got)
	}
	for _, v := range got {
		if v.BackgroundCallable {
			t.Fatal("discovery granted action authority")
		}
	}
	got[0].Name = "changed"
	if r.ResearchInventory(t.Context())[0].Name != "read.actual" {
		t.Fatal("inventory mutated registry")
	}
	var empty *dispatch.Dispatcher
	if empty.ResearchInventory(t.Context()) != nil {
		t.Fatal("nil registry invented capabilities")
	}
}
