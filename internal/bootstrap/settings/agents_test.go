package settings

import (
	"slices"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/config"
	"github.com/dearsprout/sprout/internal/features/assistant"
	"github.com/dearsprout/sprout/internal/registry"
)

func TestBrowserBudgetAndGrants(t *testing.T) {
	c, err := registry.Load([]registry.Level{{Name: "builtin", FS: assistant.BuiltinAgents}})
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Models: config.ModelConfiguration{
		Background: config.TextSelection{Provider: "p", Model: "auto", Thinking: "enabled", Timeout: "180s"},
		Browser:    config.TextSelection{Provider: "p", Model: "flash", ImageInput: true, Thinking: "disabled", Timeout: "90s"},
	}}
	v, err := assemble(c, Options{Config: cfg}, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := v.Agents["browser"].Agent

	if !a.Model.ImageInput || a.Model.Ref != "p/flash" || a.Model.Timeout != 90*time.Second || v.Agents["feed"].Agent.Model.Ref != "p/auto" || v.Agents["proactivity"].Agent.Model.Ref != "p/auto" {
		t.Fatal("incorrect specialist model routing")
	}
	if a.Budget.MaxSteps != 16 || !slices.Contains(a.Tools, "browser.report") || slices.Contains(a.Tools, "*") || v.Agents["subagent"].Agent.Budget.MaxSteps != 8 {
		t.Fatalf("wrong browser profile: %+v", a)
	}
}
