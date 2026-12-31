package settings

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/dearsprout/sprout/extensions"
	resources "github.com/dearsprout/sprout/internal/adapters/exec/resources"
	"github.com/dearsprout/sprout/internal/bootstrap/roles"
	"github.com/dearsprout/sprout/internal/capabilities/skill"
	"github.com/dearsprout/sprout/internal/capabilities/web"
	"github.com/dearsprout/sprout/internal/config"
	"github.com/dearsprout/sprout/internal/features/assistant"
	"github.com/dearsprout/sprout/internal/features/identity"
	assets "github.com/dearsprout/sprout/internal/features/prompts"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	"github.com/dearsprout/sprout/internal/registry"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/engine/builtin"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/security"
	review "github.com/dearsprout/sprout/internal/security/review"
)

type assembled struct {
	catalog  *registry.Catalog
	Routes   *ModelRoutes
	search   *web.Service
	Agents   assistant.Registry
	Payload  json.RawMessage
	Skills   []skill.Skill
	Snapshot assets.Snapshot
}

func assemble(c *registry.Catalog, cfg Options, checks review.Reviewers) (*assembled, error) {
	available, err := c.Skills([]string{"*"})
	if err != nil {
		return nil, err
	}
	out := &assembled{Agents: assistant.Registry{}, Skills: available}
	for _, d := range c.Agents() {
		role := cfg.Models.TextRole(d.ModelRole)
		blocks, err := c.Prompts(d.Prompts)
		if err != nil {
			return nil, err
		}
		bp := roles.BlueprintFor(d.ID)
		timeout, _ := time.ParseDuration(role.Timeout)
		a := agent.Agent{ID: d.ID, Description: d.Description, Model: agent.Model{ImageInput: role.ImageInput, Ref: role.Provider + "/" + role.Model, Timeout: timeout, Thinking: llm.ThinkingMode(role.Thinking)}, Tools: d.Tools, Prompts: blocks, Context: d.Context, Budget: d.Budget, Hooks: bp.Hooks}
		if d.ID == "subagent" || d.ID == "browser" {
			a.Dynamic = []prompt.Dynamic{roles.Clock}
		}
		if a.Budget.MaxSteps == 0 {
			a.Budget.MaxSteps = 8
		}
		if err := a.Validate(); err != nil {
			return nil, err
		}
		if a.Context.CompactAt > 0 {
			a.Compact = builtin.WindowCompactors(func(ctx context.Context) string {
				return promptdata.Resolve(ctx, "session/compact-results")
			})
		}
		a.Authorize = append([]tool.Authorizer{security.Revocation(func(ctx context.Context, action tool.Action) (bool, error) {
			return ctx.Err() != nil || action.RunID == "", nil
		})}, bp.Authorize...)
		a.ReviewInput = append([]agent.InputReviewer{security.PromptInjection(checks)}, bp.ReviewInput...)
		a.ReviewOutput = append([]agent.OutputReviewer{security.ContentSafety(checks)}, bp.ReviewOutput...)
		out.Agents[d.ID] = assistant.Definition{Agent: a, Skills: d.Resources, RequiredToolFlags: d.RequiredToolFlags}
	}
	// Internal consumers inherit the declared grants and reviews of their
	// catalog definition. One-shot observers never dispatch tools.
	for name, base := range map[string]string{
		"mailbox": "subagent", "memory": "subagent", "research": "subagent", "proactivity": "subagent", "ideas": "subagent", "goal_bookkeeping": "subagent", "app_task": "subagent", "app_builder": "subagent",
		"scheduled": "chat", "side_chat": "chat", "goal": "chat", "publication": "chat", "onboarding": "chat", "public_research": "subagent", "activity": "subagent", "title": "subagent", "voice-summary": "subagent",
		"feed_wire": "feed", "feed_topic_plan": "feed",
	} {
		if _, defined := out.Agents[name]; defined {
			continue
		}
		d, ok := out.Agents[base]
		if !ok {
			continue
		}
		d.Agent.ID = name
		if base == "subagent" {
			d.Agent.Dynamic = nil
		}
		if name == "scheduled" || name == "publication" || name == "onboarding" {
			d.Agent.Dynamic = []prompt.Dynamic{roles.Clock}
		}
		if name == "activity" || name == "title" || name == "voice-summary" {

			role := cfg.Models.Summary
			timeout, _ := time.ParseDuration(role.Timeout)
			d.Agent.Model = agent.Model{Ref: role.Provider + "/" + role.Model, Timeout: timeout, Thinking: role.Thinking}
		}
		if name == "scheduled" || name == "app_builder" {
			r := cfg.Models.Background
			timeout, _ := time.ParseDuration(r.Timeout)
			d.Agent.Model = agent.Model{Ref: r.Provider + "/" + r.Model, Thinking: r.Thinking, Timeout: timeout}
			if name == "app_builder" {
				m, _ := cfg.textSpec(cfg.ModelProviders[r.Provider], r.Model)
				d.Agent.Model.ImageInput = slices.Contains(m.Inputs, "image")
			}
		}
		out.Agents[name] = d
	}
	for id, d := range out.Agents {
		position := roles.Position(id)
		if position == "" {
			continue
		}
		route := cfg.ResolveRole(position)
		if route == (config.Role{}) {
			if position == "main" || position == "background" {
				d.Agent.Model.Thinking = effectiveBuiltin(cfg, position).Thinking
				out.Agents[id] = d
			}
			continue
		}
		if route.External() {
			d.Agent.Model = agent.Model{Runtime: route.Runtime, Ref: route.Model, Thinking: route.Thinking}
		} else {
			v := effectiveBuiltin(cfg, position)
			timeout, _ := time.ParseDuration(v.Timeout)
			spec, _ := cfg.textSpec(cfg.ModelProviders[v.Provider], v.Model)
			d.Agent.Model = agent.Model{Runtime: "builtin", Ref: v.Provider + "/" + v.Model, Thinking: v.Thinking, Timeout: timeout, ImageInput: v.ImageInput || slices.Contains(spec.Inputs, "image")}
		}
		out.Agents[id] = d
	}
	return out, nil
}

const builtinSkills = "builtin:skills"

// Runtime tools and the catalog share the same read-only package root.
type skillResources struct{}

func (skillResources) OpenRoot(dir, child string) (fs.FS, func(), error) {
	if dir != builtinSkills {
		return (resources.Reader{}).OpenRoot(dir, child)
	}
	root := "skills"
	if child != "" {
		if !fs.ValidPath(child) {
			return nil, nil, fs.ErrInvalid
		}
		root += "/" + child
	}
	sub, err := fs.Sub(extensions.Skills, root)
	return sub, func() {}, err
}

func LoadExtensions(ctx context.Context, initial *ModelRoutes, prompts *assets.Catalog, checks review.Reviewers, log *slog.Logger, search SearchDeps) (*registry.Live[assembled], func(), error) {
	cfg := initial.Config
	if err := EnsureAssistantHome(cfg.Config); err != nil {
		return nil, nil, err
	}
	sources := registry.Sources{Overrides: resources.Directory(filepath.Join(cfg.Home, "overrides", "prompts")), Builtin: builtinFS{}, Instance: resources.Directory(filepath.Join(cfg.Home, "extensions")), Workspace: resources.Directory(cfg.WorkspaceDir), Resources: skillResources{}, Bundled: builtinSkills, Installed: cfg.SkillsDir, Prompts: func() ([]prompt.Block, error) {
		snap, err := prompts.ReadCandidate()
		if err != nil {
			return nil, err
		}
		return snap.Blocks(), nil
	}}
	if cfg.SkillsDir != "" {
		sources.InstalledFiles = resources.Directory(cfg.SkillsDir)
	}
	live, stop, err := registry.Start(ctx, sources, func(c *registry.Catalog, previous *assembled) (*assembled, error) {
		routes := initial
		if previous != nil {
			routes = previous.Routes
		}
		webService, err := search.build(c.SearchSources(), cfg.Secrets)
		if err != nil {
			return nil, err
		}
		return bindModels(c, routes, checks, webService)
	}, log)
	if err != nil {
		return nil, nil, err
	}
	// Cold start and reset both pass here before the request gate opens.
	// Seed once from the initial merged snapshot, never on a live reload.
	snapshot := assets.WithSnapshot(ctx, live.Load().Snapshot)
	if err := identity.NewDocuments(cfg.AssistantHome()).EnsurePersona(snapshot); err != nil {
		stop()
		return nil, nil, fmt.Errorf("initialize persona: %w", err)
	}
	prompts.Follow(func() assets.Snapshot { return live.Load().Snapshot })
	return live, stop, nil
}

func bindModels(c *registry.Catalog, routes *ModelRoutes, checks review.Reviewers, search *web.Service) (*assembled, error) {
	out, err := assemble(c, routes.Config, checks)
	if err != nil {
		return nil, err
	}
	out.catalog, out.Routes, out.search = c, routes, search
	models := map[string]agent.Model{}
	for name, d := range out.Agents {
		if m := d.Agent.Model; m.Runtime != "" && m.Runtime != "builtin" {
			d.Agent.Compact = nil
			d.Agent.Model.ImageInput = routes.vision[m.Runtime][m.Ref]
			out.Agents[name] = d
		}
		if name == "feed" && routes.Config.Roles[config.FeedPlanning].Runtime == "builtin" && !routes.Config.ResolveRole("feed").External() {
			base := routes.Config.BuiltinRole(config.FeedPlanning)
			timeout, _ := time.ParseDuration(base.Timeout)
			d.FeedPlanningModel = agent.Model{Ref: base.Provider + "/" + base.Model, Thinking: base.Thinking, Timeout: timeout}
			out.Agents[name] = d
			models["@feed_planning"] = d.FeedPlanningModel
		}
		models[name] = d.Agent.Model
	}
	models["@image"] = routes.imageModel()
	if sel := routes.Config.Models.Video; sel.Provider != "" {
		models["@video"] = agent.Model{Ref: sel.Provider + "/" + sel.Model}
	}
	defs, err := c.Freeze(models)
	if err != nil {
		return nil, err
	}
	blocks, err := c.Prompts([]string{"*"})
	if err != nil {
		return nil, err
	}
	snap, err := assets.FromBlocks(blocks)
	if err != nil {
		return nil, err
	}
	out.Snapshot = snap.Bind(defs)
	out.Payload, err = json.Marshal(out.Snapshot)
	if err != nil {
		return nil, err
	}
	_, err = assets.Decode(out.Payload)
	return out, err
}

func restoreAgents(cfg config.Config, checks review.Reviewers) func(assets.Snapshot) (assistant.Registry, error) {
	return restoreConfiguredAgents(Options{Config: cfg}, checks)
}
func restoreConfiguredAgents(cfg Options, checks review.Reviewers) func(assets.Snapshot) (assistant.Registry, error) {
	return func(snap assets.Snapshot) (assistant.Registry, error) {
		c, models, err := registry.Restore(snap.Definitions(), snap.Blocks())
		if err != nil {
			return nil, err
		}
		out, err := assemble(c, cfg, checks)
		if err != nil {
			return nil, err
		}
		for id, d := range out.Agents {
			model, ok := models[id]
			if !ok {
				return nil, fmt.Errorf("missing pinned model %q", id)
			}
			// An old task cannot grant vision to a route no longer configured for it.
			if model.Runtime != "" && model.Runtime != "builtin" {
				d.Agent.Compact = nil
			} else if d.Agent.Model.Runtime == "" || d.Agent.Model.Runtime == "builtin" {
				model.ImageInput = model.ImageInput && d.Agent.Model.ImageInput && model.Ref == d.Agent.Model.Ref
			}
			d.Agent.Model = model
			if id == "feed" {
				d.FeedPlanningModel = models["@feed_planning"]
			}
			d.ImageModel = models["@image"]
			d.VideoModel = models["@video"].Ref
			out.Agents[id] = d
		}
		return out.Agents, nil
	}
}

func EnsureAssistantHome(cfg config.Config) error {
	dir := cfg.AssistantHome()
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("instance-id or workspace directory missing")
	}
	// Never register an assistant over executable definitions or CLI state.
	if cfg.Home != "" {
		actual := resolveParentDirs(dir)
		for _, protected := range []string{filepath.Join(cfg.Home, "extensions"), filepath.Join(cfg.Home, "private"), filepath.Join(cfg.Home, "work"), cfg.CacheDir()} {
			if protected == "" {
				continue
			}
			for _, pair := range [][2]string{{dir, protected}, {actual, resolveParentDirs(protected)}} {
				for i := range pair {
					if rel, err := filepath.Rel(pair[i], pair[1-i]); err == nil && filepath.IsLocal(rel) {
						return fmt.Errorf("assistant home overlaps %s", protected)
					}
				}
			}
		}
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return fmt.Errorf("assistant home must be a real directory: %s", dir)
	}
	return nil
}

// Check aliases before creating the assistant's instance-specific directory.
func resolveParentDirs(path string) string {
	for dir := filepath.Clean(path); ; dir = filepath.Dir(dir) {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			if rel, err := filepath.Rel(dir, path); err == nil {
				return filepath.Join(real, rel)
			}
		}
		if dir == filepath.Dir(dir) {
			return path
		}
	}
}
