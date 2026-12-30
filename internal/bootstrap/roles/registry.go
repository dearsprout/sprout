// Package roles composes the work blueprints used by the job router.
package roles

import (
	"context"
	"fmt"
	"time"

	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	"github.com/dearsprout/sprout/internal/features/apps/tasks"
	"github.com/dearsprout/sprout/internal/features/chat"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/delegation/roles"
	"github.com/dearsprout/sprout/internal/features/mailbox"
	"github.com/dearsprout/sprout/internal/features/onboarding"
	"github.com/dearsprout/sprout/internal/features/proactivity/research"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/engine/dispatch"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
	"github.com/dearsprout/sprout/internal/runtime/tool"
)

func Blueprints() map[string]assistantdata.Blueprint {
	return map[string]assistantdata.Blueprint{
		"chat": chat.Chat, "side_chat": chat.Chat, "scheduled": chat.Chat, "goal": chat.Chat,
		"subagent": roles.Child, "browser": roles.Browser, "publication": roles.PublicationBlueprint,
		"onboarding": onboarding.Blueprint, "mailbox": mailbox.Blueprint,
		"research": research.Blueprint, "public_research": research.Public, dynamicdata.TaskWorkKind: tasks.Blueprint,
	}
}
func Key(w workdata.Work) string {
	if w.Kind == workdata.KindChat {
		switch {
		case w.OnboardingPhase != "":
			return "onboarding"

		case w.DelegationContinuation:
			return "publication"
		case w.GoalCategory.Valid():
			return "goal"
		case w.Scheduled || w.BackgroundSilent || w.DelegationRecipientID != "":
			return "scheduled"
		case w.SessionKind == chatdata.SessionSideChat:
			return "side_chat"
		}
	}
	if w.Kind == workdata.KindSubagent && w.DelegationRole == workdata.DelegationAppBuilder {
		return workdata.DelegationAppBuilder
	}
	if w.Kind == workdata.KindSubagent && w.DelegationRole == workdata.DelegationBrowser {
		return "browser"
	}
	if w.Kind == workdata.KindResearch && w.ScheduledPublicResearch {
		return "public_research"
	}
	return w.Kind
}

type Engines struct {
	Runs     dispatch.RuntimeReader
	External map[string]agent.Engine
}

// Entry binds the published engines and preserves the caller's usage category.
func Entry(engine agent.Engine, bindings ...Engines) agent.Entry {
	engines := map[string]agent.Engine{"builtin": engine}
	var runs dispatch.RuntimeReader
	for _, b := range bindings {
		runs = b.Runs
		for name, v := range b.External {
			engines[name] = v
		}
	}
	run := dispatch.Entry(engines, func(string) string { return "builtin" }, runs)
	return func(ctx context.Context, a *agent.Agent, in agent.RunInput, sink agent.EventSink) (agent.RunResult, error) {
		if a != nil && llm.Category(ctx) == "unclassified" {
			ctx = llm.WithCategory(ctx, a.ID)
		}
		return run(ctx, a, in, sink)
	}
}

func Clock(ctx context.Context, in prompt.RenderInput) (string, error) {
	return fmt.Sprintf("当前 UTC 时间：%s。", time.Now().UTC().Format(time.RFC3339)), nil
}

type Blueprint struct {
	Hooks        []hook.Hook
	Authorize    []tool.Authorizer
	ReviewInput  []agent.InputReviewer
	ReviewOutput []agent.OutputReviewer
}

func BlueprintFor(id string) Blueprint {
	switch id {
	case "chat", "subagent", "feed", "browser":
		return Blueprint{}
	default:
		// New agents cannot inherit the authority of a host role.
		return Blueprint{Authorize: []tool.Authorizer{func(context.Context, tool.Action) (hook.Decision, error) {
			return hook.Decision{Verdict: hook.Deny}, nil
		}}}
	}
}

// Position has no default. Unknown catalog entries cannot inherit a host's
// runtime or privileges merely by declaring a model_role.
func Position(id string) string {
	switch id {
	case "chat", "side_chat", "goal", "publication", "onboarding":
		return "main"
	case "goal_bookkeeping", "memory":
		return "organize"
	case "feed", "feed_wire", "feed_topic_plan":
		return "feed"
	case "title", "activity", "voice-summary":
		return "summary"
	case "browser":
		return "browser"
	case "mailbox", "subagent", "scheduled", "research", "public_research", "proactivity", "ideas", "app_task", "app_builder", "app_inference":
		return "background"
	}
	return ""
}
