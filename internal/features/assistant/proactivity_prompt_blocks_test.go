package assistant

import (
	"context"
	"crypto/sha256"
	"fmt"
	ideaJob "github.com/dearsprout/sprout/internal/features/ideas/daily"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	"testing"
)

// Pin the reviewed Chinese assembly, including shared research
// contracts. Intentional prompt changes update this baseline after review.
func TestProactivityPromptMigrationBaseline(t *testing.T) {
	cases := []struct{ name, text, digest string }{
		{"proactivePreparePrompt", observer.ProactivePreparePrompt(context.Background()), "952655563caa31c9759509fb33ba3b58c96bf977af905bc08972d21d79c02e62"},
		{"proactiveSelectPrompt", observer.ProactiveSelectPrompt(context.Background()), "3d3d3ce2cbf96916820ad6866737d79c3c41295b3dd39d532bd683f36fc5effb"},
		{"proactiveIdeaPreparePrompt", ideaJob.ProactiveIdeaPreparePrompt(context.Background()), "f5b9b9ceb5ae224f4aa2a1d07e9aa8e27a0557474d895267ca2561e717d13ad5"},
		{"proactiveDailySelectPrompt", ideaJob.ProactiveDailySelectPrompt(context.Background()), "9b5f569b1bc4eec8a4ed5f5a8bcdcab86c1c454e8e01cab527ec433c47f9e3e6"},
		{"proactiveToolsContract", observer.ProactiveToolsContract(context.Background()), "ab8eeb325386c0010b3ff51e7946059abc0ce826ca2fdacd7f1964e3e0ab1596"},
		{"proactiveCapabilityQueryPrompt", observer.ProactiveCapabilityQueryPrompt(context.Background()), "be96d435fd2119a285bf1ee64803dd973e2305dad4e7881d524203e36f23d3f2"},
		{"proactiveCapabilityReadPrompt", observer.ProactiveCapabilityReadPrompt(context.Background()), "5c95e55a001d27d8fd92101a983cb19eb480597a3fbbf47317007d72b2f0422d"},
		{"proactiveCapabilityResourcePrompt", observer.ProactiveCapabilityResourcePrompt(context.Background()), "a487f71bed1ff0964fb17b46c9680773da675aeeeec348fbdc1179b69f03a048"},
		{"proactiveDeliveryPrompt", observer.ProactiveDeliveryPrompt(context.Background()), "77d1b0d96dcc45b45652c2aecb09e8963a6f4a6e3023e89ed8e17a8bf8f68fd1"},
		{"proactiveDeliveryReviewPrompt", observer.ProactiveDeliveryReviewPrompt(context.Background()), "6dc37305dddc927acc12cbfe85916fecf06d7d29df15485b7abb9b6715f6efd6"},
		{"proactiveIdeaReviewPrompt", ideaJob.ProactiveIdeaReviewPrompt(context.Background()), "4ee5d7b178be1c5e0925554a92ddcd1e4c7630836d1aa361f5784ddb252e7e5a"},
		{"proactiveIdeaRepairPrompt", ideaJob.ProactiveIdeaRepairPrompt(context.Background()), "f0f7ebc7abc0017001f12be54e13d0485ffcb644a2c995e95f20f1b02d1002e0"},
		{"proactiveLocalQueryPrompt", observer.ProactiveLocalQueryPrompt(context.Background()), "5822510f2ccb0b078185fcdbd19c0aafa691463abea9689c23ed994471010247"},
		{"proactiveLocalUserPrompt", observer.ProactiveLocalUserPrompt(context.Background()), "e895f4661a41ea1d78547e184481067a4f662bd43eaeb2ba9e8766cb23590adb"},
		{"proactiveLocalGoalPrompt", observer.ProactiveLocalGoalPrompt(context.Background()), "7348a32e0392ee76dc7cdd3c0d69dd2400b1bf49efd3581ed59b2e3d63493d3b"},
		{"ideaMaintenancePrompt", ideaJob.IdeaMaintenancePrompt(context.Background()), "771de19a7c4f5e14e1cd101f4fdb9033510b4a61483a6c9606d8f046ffd91993"},
		{"ideaMaintenanceReviewPrompt", ideaJob.IdeaMaintenanceReviewPrompt(context.Background()), "223cec881e86973c9a17eb30358174e42030231122b2614528bc0af5af226cf9"},
		{"proactiveRemainingWorkPrompt", observer.ProactiveRemainingWorkPrompt(context.Background()), "ffb29a0d33e6e587f2206fb23152fa35a7eb5c33793066a9539650abb0e78b66"},
		{"proactiveResearchPrompt", observer.ProactiveResearchPrompt(context.Background()), "355b112f2c17890d04c8c61a1285244f915cea4f8add6a0fb505f7f6667ecf3e"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := fmt.Sprintf("%x", sha256.Sum256([]byte(c.text))); got != c.digest {
				t.Fatalf("instruction changed from current baseline: %s", got)
			}
		})
	}
}
