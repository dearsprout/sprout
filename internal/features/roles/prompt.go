// Package session prepares the context for a durable conversation turn.
package roles

import (
	"context"
	"fmt"
	"strings"
	"time"

	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	browserdata "github.com/dearsprout/sprout/internal/features/browser/contract"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	skillcontext "github.com/dearsprout/sprout/internal/features/skills"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func instruction(ctx context.Context) string { return promptdata.Resolve(ctx, "session/instruction") }

func continuationInstruction(ctx context.Context) string {
	return promptdata.Resolve(ctx, "session/continuation")
}

func identityInstruction(ctx context.Context) string {
	return promptdata.Resolve(ctx, "session/identity")
}

func chatRouting(ctx context.Context) string { return promptdata.Resolve(ctx, "session/routing") }

func browserTaskRouting(ctx context.Context) string { return promptdata.Resolve(ctx, "browser/task") }

func publicResearchRouting(ctx context.Context) string {
	return promptdata.Resolve(ctx, "research/public")
}

func researchInstruction(ctx context.Context) string {
	return promptdata.Resolve(ctx, "research/decision")
}

func SystemPrompt(ctx context.Context, work workdata.Work, catalogue []skills.Skill, now time.Time, identityProfile identitydata.Profile, assistantHome string) string {
	resolve := func(id string) string {
		return strings.ReplaceAll(promptdata.Resolve(ctx, id), "{{assistant_home}}", assistantHome)
	}
	var system strings.Builder
	if work.Kind == workdata.KindResearch {
		system.WriteString(researchInstruction(ctx))
		if work.ConnectorFollowup() {
			system.WriteString(promptdata.Resolve(ctx, "research/scheduled-connectors"))
		} else if work.Scheduled {
			system.WriteString(promptdata.Resolve(ctx, "research/scheduled-condition"))
		}
		if !now.IsZero() {
			fmt.Fprintf(&system, "\n当前 UTC 时间：%s。\n", now.UTC().Format(time.RFC3339))
		}
		return system.String()
	}
	system.WriteString(instruction(ctx))
	system.WriteString("\n\n")
	if work.Kind == workdata.KindChat {
		for _, id := range []string{"session/personality", "session/context", "session/style", "session/environment", "session/scheduling"} {
			system.WriteString(resolve(id))
			system.WriteString("\n\n")
		}
	}
	if work.InteractiveChat() {
		system.WriteString(promptdata.Resolve(ctx, "memory/write"))
	} else {
		system.WriteString(promptdata.Resolve(ctx, "memory/read-only"))
	}
	system.WriteString("\n")
	system.WriteString(promptdata.Resolve(ctx, "session/security"))
	system.WriteString("\n\n")
	system.WriteString(promptdata.Resolve(ctx, "shared/authority"))
	system.WriteString("\n")
	system.WriteString(continuationInstruction(ctx))
	system.WriteString("\n\n")
	system.WriteString(promptdata.WorkRules(ctx))
	system.WriteString("\n\n")
	system.WriteString(identityInstruction(ctx))
	system.WriteString("\n<identity_profile>\n")
	system.Write(identitydata.ProfileJSON(identityProfile))
	system.WriteString("\n</identity_profile>\n")
	if work.Kind == workdata.KindChat {
		if !work.Scheduled && !work.DelegationContinuation {
			system.WriteString(chatRouting(ctx))
			system.WriteString("\n\n")
			system.WriteString(promptdata.Resolve(ctx, "browser/root-routing"))
		}
		system.WriteString(promptdata.Resolve(ctx, "session/quick-replies"))
		system.WriteString(promptdata.Resolve(ctx, "session/identity-update"))
		if work.GoalCategory.Valid() {
			fmt.Fprintf(&system, promptdata.Resolve(ctx, "session/goal-setup"), work.GoalCategory)
		}
	}
	if !now.IsZero() {
		fmt.Fprintf(&system, "\n当前 UTC 时间：%s。\n", now.UTC().Format(time.RFC3339))
	}
	if work.Kind == workdata.KindSubagent {
		switch work.DelegationRole {
		case workdata.DelegationBrowser:
			system.WriteString(browserTaskRouting(ctx))
			system.WriteString("\n\n")
			system.WriteString(browserdata.BrowserModeInstructions(ctx, work))
		case workdata.DelegationPublicResearch:
			system.WriteString(publicResearchRouting(ctx))
		default:
			system.WriteString(resolve("delegation/general-task"))
		}
	}
	return skillcontext.SkillGuidance(ctx, system.String(), catalogue)
}
