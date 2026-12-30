package assistant

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	"github.com/dearsprout/sprout/internal/features/activity"
	browserdata "github.com/dearsprout/sprout/internal/features/browser/contract"
	"github.com/dearsprout/sprout/internal/features/feed/editorial"
	"github.com/dearsprout/sprout/internal/features/ideas"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
	"github.com/dearsprout/sprout/internal/features/proactivity/observer"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	agentrole "github.com/dearsprout/sprout/internal/features/roles"
	skillcontext "github.com/dearsprout/sprout/internal/features/skills"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

// These digests pin assembled instructions, including the delegation and
// public-research contracts and the composed evidence/taste fragments.
func TestRuntimePromptDefaultsPreserveBytes(t *testing.T) {
	cases := []struct {
		name    string
		resolve func(context.Context) string
		sha     string
	}{
		{"activityMonitorPrompt", activity.TitlePrompt, "2d210ebc980dc5eb613ec8e1b7755b08ba82e39f886ac2255f7f61a9e3c44fcd"},
		{"coordinatorInstructions", coordinatorInstructions, "770cc71d0b4141ab9d3bc0f565bb0e5e7ade49959266525e91636f302c782b97"},
		{"coordinatorSynthesisInstructions", coordinatorSynthesisInstructions, "0825dc0d680617830a672868860a6ed5d7d2f99af1a2d1611974249e831c7f26"},
		{"dynamicAppTaskPrompt", dynamicAppTaskPrompt, "eaf66bb4742d1ef814af6721e39e8dd310623373900ea4b4dd5f8779c1cf8cd9"},
		{"feedTopicComposerPrompt", editorial.FeedTopicComposerPrompt, "d98f696156c44f634463c188dc7d4bacc833cd9a3e8b4595358a73e1c4185c46"},
		{"scheduledPublicResearchPrompt", scheduledPublicResearchPrompt, "3e6ac993bc85e533af1b4cb81f90e6af5452a987297fad71e6931df60114e508"},
		{"feedTasteEditorPrompt", editorial.FeedTasteEditorPrompt, "6456b8d1e5ad71de4d332e0ca57dc91dafc59d706af3868214b27e5c95e0ae72"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := fmt.Sprintf("%x", sha256.Sum256([]byte(tc.resolve(context.Background()))))
			if got != tc.sha {
				t.Fatalf("default assembly changed: %s", got)
			}
		})
	}
}

func TestRuntimePromptConsumersUseCapturedContext(t *testing.T) {
	cases := []struct {
		id      string
		resolve func(context.Context) string
	}{
		{"feed/taste-editor", editorial.FeedTasteEditorPrompt},
		{"proactivity/research-select", observer.ProactiveResearchPrompt},
		{"proactivity/host-tools", observer.ProactiveSelectPrompt},
		{"proactivity/prepare", observer.ProactivePreparePrompt},
		{"delegation/coordinator", coordinatorInstructions},
		{"delegation/synthesis", delegationSynthesisInstructions},
		{"app/task", dynamicAppTaskPrompt},
		{"activity/status-title", activity.TitlePrompt},
		{"session/instruction", func(ctx context.Context) string {
			return agentrole.SystemPrompt(ctx, workdata.Work{Submission: workdata.Submission{Kind: "chat"}}, nil, time.Time{}, identitydata.Profile{}, "/test/assistant")
		}},
		{"session/identity-update", func(ctx context.Context) string {
			return agentrole.SystemPrompt(ctx, workdata.Work{Submission: workdata.Submission{Kind: "chat"}}, nil, time.Time{}, identitydata.Profile{}, "/test/assistant")
		}},
		{"session/onboarding", onboardingPrompt},
		{"browser/foreground-task", func(ctx context.Context) string {
			return browserdata.BrowserModeInstructions(ctx, workdata.Work{})
		}},
		{"browser/background-task", func(ctx context.Context) string {
			return browserdata.BrowserModeInstructions(ctx, workdata.Work{Submission: workdata.Submission{BackgroundSilent: true}})
		}},
		{"session/persona-guidance", func(ctx context.Context) string {
			return identitydata.PersonaGuidance(ctx, identitydata.PersonaMarkdown{Memory: "Saved user context"})
		}},
		{"session/skill-guidance", func(ctx context.Context) string {
			return skillcontext.SkillGuidance(ctx, "system", []skills.Skill{{ID: "fixture"}})
		}},
		{"idea/preparation-contract", ideas.PreparationContract},
	}
	for _, id := range []string{"session/personality", "session/context", "session/style", "session/environment", "session/scheduling", "session/security", "session/routing"} {
		cases = append(cases, struct {
			id      string
			resolve func(context.Context) string
		}{id, func(ctx context.Context) string {
			return agentrole.SystemPrompt(ctx, workdata.Work{Submission: workdata.Submission{Kind: "chat"}}, nil, time.Time{}, identitydata.Profile{}, "/test/assistant")
		}})
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			dir := t.TempDir()
			marker := "\nOVERRIDE_FOR_" + tc.id
			base := promptdata.Block(tc.id)
			body := base + marker
			target := filepath.Join(dir, tc.id+".md")
			if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			manifest := prompt.Manifest{Version: 1, Files: []prompt.File{{ID: tc.id, BaseSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(base))), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(body)))}}}
			raw, _ := json.Marshal(manifest)
			if err := os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := prompt.Apply(dir); err != nil {
				t.Fatal(err)
			}
			catalog, err := prompt.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			snapshot, err := catalog.Reload()
			if err != nil {
				t.Fatal(err)
			}
			ctx := prompt.WithSnapshot(context.Background(), snapshot)
			if !strings.Contains(tc.resolve(ctx), marker) {
				t.Fatal("captured override did not reach consumer")
			}
			if strings.Contains(tc.resolve(context.Background()), marker) {
				t.Fatal("override leaked into default context")
			}
			if err := os.Remove(target); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(tc.resolve(ctx), marker) {
				t.Fatal("captured consumer depends on current override file")
			}
		})
	}
}
