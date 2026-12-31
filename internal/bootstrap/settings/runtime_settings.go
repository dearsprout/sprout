package settings

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/agent/acp"
	releaseinfo "github.com/dearsprout/sprout/internal/bootstrap/release"
	"github.com/dearsprout/sprout/internal/config"
	"github.com/dearsprout/sprout/internal/features/modelsettings"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	"github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (m *ModelRoutes) runtimeSettings() {
	cfg := m.Config
	m.Settings.Version = releaseinfo.BuildVersion
	m.Settings.BuiltinFrom = make(map[data.Role]string)
	m.Settings.BuiltinModel = func(provider, id string) modelsettings.RuntimeModel {
		c := m.Settings.Connections[provider]
		p := cfg.ModelProviders[provider]
		p.BaseURL = c.BaseURL
		spec, declared := cfg.textSpec(p, id)
		v := modelsettings.RuntimeModel{ProviderID: provider, ID: id, Name: id, ImageInput: slices.Contains(spec.Inputs, "image"), Thinking: []string{}}
		if c.Protocol == "chat_completions" {
			if !declared {
				v.Thinking = []string{"enabled"}
				if id != "auto" {
					v.Thinking = append(v.Thinking, "disabled")
				}
			}
			for _, level := range spec.Thinking {
				if level != llm.ThinkingDefault {
					v.Thinking = append(v.Thinking, string(level))
				}
			}
		}
		return v
	}
	for _, name := range config.TextRoleNames() {
		parent := config.ParentRole(name)
		r, v := cfg.Roles[name], cfg.ResolveRole(name)
		a := modelsettings.Assignment{ID: data.Role(name), Parent: parent, Editable: m.Settings.ReadOnly == "",
			Explicit:  data.Selection{Runtime: r.Runtime, ModelID: r.Model, Thinking: string(r.Thinking)},
			Effective: data.Selection{Runtime: v.Runtime, ModelID: v.Model, Thinking: string(v.Thinking)}}
		if v.External() {
			for _, selection := range []*data.Selection{&a.Explicit, &a.Effective} {
				if !modelsettings.PublicRuntimeValue(selection.ModelID) {
					selection.ModelID = ""
				}
				if !modelsettings.PublicRuntimeValue(selection.Thinking) {
					selection.Thinking = ""
				}
			}
			if parent != "" && cfg.ResolveRole(parent).Runtime == v.Runtime && (r.Runtime == "" || r.Model == "" || r.Thinking == "") {
				a.InheritedFrom = parent
			}
		} else {
			a.Explicit.ProviderID = r.Provider
			b := effectiveBuiltin(cfg, name)
			if r.Model == "" && cfg.Models.TextRoles()[name] == (config.TextSelection{}) && name != "main" {
				m.Settings.BuiltinFrom[a.ID] = cfg.BuiltinPath("main")
				if parent == "background" && cfg.Models.Background.Provider != "" {
					m.Settings.BuiltinFrom[a.ID] = cfg.BuiltinPath("background")
				}
			}
			a.Effective = data.Selection{Runtime: "builtin", ProviderID: b.Provider, ModelID: b.Model, Thinking: string(b.Thinking)}
		}
		if a.Effective.Thinking == "" {
			a.Effective.Thinking = "default"
		}
		m.Settings.Assignments = append(m.Settings.Assignments, a)
	}
	image := cfg.Roles["image"]
	a := modelsettings.Assignment{ID: data.Image, Editable: m.Settings.ReadOnly == "", Explicit: data.Selection{Runtime: image.Runtime}}
	a.Effective = a.Explicit
	if !image.External() {
		a.Effective = data.Selection{Runtime: "builtin", ProviderID: cfg.Models.Image.Provider, ModelID: cfg.Models.Image.Model}
	}
	m.Settings.Assignments = append(m.Settings.Assignments, a)
	names := slices.Sorted(maps.Keys(cfg.Runtimes))
	for _, kind := range []string{"codex", "qoder", "antigravity"} {
		var entries []string
		for _, name := range names {
			if cfg.Runtimes[name].Type == kind {
				entries = append(entries, name)
			}
		}
		if len(entries) == 0 {
			name := kind
			for n := 2; cfg.Runtimes[name].Type != ""; n++ {
				name = fmt.Sprintf("%s_%d", kind, n)
			}
			entries = []string{name}
		}
		for _, name := range entries {
			// A catalog query must never rewrite the config of an executing CLI.
			driver := newDriver(cfg.CacheDir(), "runtime-catalog", name, config.Runtime{Type: kind, Path: cfg.Runtimes[name].Path})
			d := &modelsettings.RuntimeSource{Name: name, Type: kind, Inspect: func(ctx context.Context, model string, quota bool) modelsettings.Runtime {
				if err := os.MkdirAll(cfg.CacheDir(), 0700); err != nil {
					return modelsettings.Runtime{Status: string(data.ProbeFailed)}
				}
				return inspectRuntime(ctx, driver, model, quota)
			}}
			m.Settings.RuntimeSources = append(m.Settings.RuntimeSources, d)
		}
	}
}

func inspectRuntime(ctx context.Context, driver external.ManagedDriver, model string, quota bool) modelsettings.Runtime {
	var v external.Status
	var err error
	if a, ok := driver.(acp.Driver); ok {
		v, err = a.InspectModel(ctx, model)
	} else {
		v, err = driver.Inspect(ctx, quota)
	}
	r := modelsettings.Runtime{Installed: !errors.Is(err, external.NotInstalled), LoggedIn: v.LoggedIn, Models: []modelsettings.RuntimeModel{}, Windows: []modelsettings.RuntimeWindow{}, Roles: []data.Role{}}
	if modelsettings.PublicRuntimeValue(v.Version) && !strings.ContainsAny(v.Version, " /") {
		r.Version = v.Version
	}
	switch {
	case !r.Installed:
		r.Status = string(data.NotInstalled)
	case quota && v.LoggedIn && len(v.Models) > 0:
		// A plan may expose the complete directory but no quota endpoint.
		r.Status = "ready"
	case errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded):
		r.Status = string(data.ProbeTimeout)
	case errors.Is(err, external.NotLoggedIn) || err == nil && !v.LoggedIn:
		r.Status = string(data.NotLoggedIn)
	case err != nil:
		r.Status = string(data.ProbeFailed)
	default:
		r.Status = "ready"
	}
	r.ImageGeneration = r.Status == "ready" && v.ImageGeneration
	switch {
	case r.Status == string(data.NotInstalled):
		r.ImageGenerationReason = "未安装运行时"
	case r.Status == string(data.NotLoggedIn):
		r.ImageGenerationReason = "运行时尚未登录"
	case r.Status == string(data.ProbeTimeout):
		r.ImageGenerationReason = "运行时查询超时"
	case r.Status != "ready" || v.ImageProbeFailed:
		r.ImageGenerationReason = "无法查询生图能力"
	case !r.ImageGeneration:
		r.ImageGenerationReason = "当前运行时或账号不支持生图"
	}
	if !v.LoggedIn {
		return r
	}
	for _, m := range v.Models {
		if !modelsettings.PublicRuntimeValue(m.ID) {
			continue
		}
		if !modelsettings.PublicRuntimeValue(m.Name) {
			m.Name = m.ID
		}
		efforts := slices.DeleteFunc(slices.Clone(m.Efforts), func(s string) bool { return !modelsettings.PublicRuntimeValue(s) })
		r.Models = append(r.Models, modelsettings.RuntimeModel{ID: m.ID, Name: m.Name, Default: m.Default, ImageInput: m.ImageInput, Thinking: efforts})
	}
	if v.Limits != nil {
		for i, w := range []*external.Window{v.Limits.Primary, v.Limits.Secondary} {
			if w == nil {
				continue
			}
			item := modelsettings.RuntimeWindow{ID: []string{"primary", "secondary"}[i], UsedPercent: w.UsedPercent, Minutes: w.WindowDurationMins}
			if w.ResetsAt > 0 && w.ResetsAt <= 253402300799 {
				at := time.Unix(w.ResetsAt, 0).UTC()
				item.ResetsAt = &at
			}
			r.Windows = append(r.Windows, item)
		}
	}
	return r
}

// Only changed external routes must pass a fresh check. An unrelated logout
// cannot block editing an account or moving a role back to its local model.
func (m *ModelRoutes) inspectRoles(ctx context.Context, previous *ModelRoutes, edited []data.Role, initial *modelsettings.Runtime) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	m.vision = map[string]map[string]bool{}
	if previous != nil {
		maps.Copy(m.vision, previous.vision)
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sources := m.Settings.RuntimeSources
	if previous != nil {
		sources = previous.Settings.RuntimeSources
	}
	errs := make([]error, len(sources))
	for i, d := range sources {
		var changed []config.Role
		for _, name := range config.TextRoleNames() {
			r := m.Config.ResolveRole(name)
			if r.Runtime == d.Name && (previous == nil || slices.Contains(edited, data.Role(name)) || previous.Config.ResolveRole(name) != r) && !slices.Contains(changed, r) {
				changed = append(changed, r)
			}
		}
		image := m.Config.Roles["image"]
		checkImage := image.Runtime == d.Name && (previous == nil || slices.Contains(edited, data.Image) || previous.Config.Roles["image"] != image)
		if len(changed) == 0 && !checkImage {
			continue
		}
		wg.Go(func() {
			selected := ""
			if len(changed) > 0 && previous != nil && changed[0].Thinking != "" && changed[0].Thinking != "default" {
				selected = changed[0].Model
			}
			var status modelsettings.Runtime
			if initial != nil && initial.Name == d.Name {
				status = *initial
			} else {
				status = d.Probe(ctx, selected, false)
			}
			if status.Status != "ready" {
				if previous != nil {
					errs[i] = data.RuntimeError(status.Status)
				}
				return
			}
			if checkImage && !status.ImageGeneration {
				errs[i] = modelsettings.ErrUnavailable
			}
			images := map[string]bool{}
			for _, model := range status.Models {
				images[model.ID] = model.ImageInput
			}
			mu.Lock()
			m.vision[d.Name] = images
			mu.Unlock()
			for _, r := range changed {
				model, err := status.Find(r.Model)
				if err == nil && model.Thinking == nil && previous != nil && r.Model != selected && r.Thinking != "" && r.Thinking != "default" {
					model, err = d.Probe(ctx, r.Model, false).Find(r.Model)
				}
				if err == nil && (model.Thinking != nil || previous != nil) {
					err = model.Check(string(r.Thinking))
				}
				if err != nil {
					errs[i] = fmt.Errorf("runtime %s: %w", d.Name, err)
					return
				}
			}
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return ctx.Err()
}

// Resolve a parent before its children so an unchanged subtree can keep following it.
func assignmentEdits(cfg config.Config, change modelsettings.AssignmentChange, choice config.Role) map[string]config.Role {
	next := cfg
	next.Roles = make(map[string]config.Role)
	maps.Copy(next.Roles, cfg.Roles)
	edits := make(map[string]config.Role)
	for _, id := range change.Roles {
		edits[string(id)] = choice
		next.Roles[string(id)] = choice
	}
	if change.KeepOthers {
		for _, name := range config.TextRoleNames() {
			if _, selected := edits[name]; selected {
				continue
			}
			old, now := cfg.ResolveRole(name), next.ResolveRole(name)
			if !old.External() && !now.External() || (old.Runtime == now.Runtime && old.Model == now.Model && effort(old.Thinking) == effort(now.Thinking)) {
				continue
			}
			if !old.External() {
				// Keep the role's own built-in base and any partial overrides.
				old.Runtime = "builtin"
			} else if old.Thinking == "" && next.ResolveRole(config.ParentRole(name)).Runtime == old.Runtime {
				old.Thinking = llm.ThinkingDefault
			}
			edits[name], next.Roles[name] = old, old
		}
		// The default planning seats use roles.summary only while both routes
		// are implicit. An explicit feed or summary would send them to feed.
		if cfg.ResolveRole("feed") == (config.Role{}) && cfg.ResolveRole("summary") == (config.Role{}) &&
			(next.ResolveRole("feed") != (config.Role{}) || next.ResolveRole("summary") != (config.Role{})) {
			summary, feed := cfg.Models.Summary, next.BuiltinRole("feed")
			if summary.Provider != "" && (summary.Provider != feed.Provider || summary.Model != feed.Model || effort(summary.Thinking) != effort(feed.Thinking)) {
				edits[config.FeedPlanning] = config.Role{Runtime: "builtin"}
			}
		}
	} else if cfg.Roles[config.FeedPlanning].Runtime != "" && (slices.Contains(change.Roles, "feed") || slices.Contains(change.Roles, data.Summary)) {
		// An explicit settings-page edit restores the normal seat selection.
		edits[config.FeedPlanning] = config.Role{}
	}
	return edits
}

func (s LiveModels) Assign(ctx context.Context, revision int64, change modelsettings.AssignmentChange) (modelsettings.Configuration, error) {
	if len(change.Roles) == 0 {
		return modelsettings.Configuration{}, recorderr.ErrInvalid
	}
	v, initial := change.Selection, change.Initial
	var edits map[string]config.Role
	choice := config.Role{Runtime: v.Runtime, Model: v.ModelID, Thinking: llm.ThinkingMode(v.Thinking)}
	if v.ProviderID != "" {
		choice.Provider = v.ProviderID
	}
	var register string
	return s.publish(ctx, revision, func(raw []byte, cfg Options) ([]byte, error) {
		if choice.External() && cfg.Runtimes[choice.Runtime].Type == "" {
			for _, d := range s.Current().RuntimeSources {
				if d.Name == choice.Runtime {
					register = d.Type
				}
			}
			if register == "" {
				return nil, recorderr.ErrNotFound
			}
		}
		if v.ProviderID != "" {
			var err error
			raw, err = s.ensureProvider(raw, cfg, v.ProviderID)
			if err != nil {
				return nil, err
			}
		}
		edits = assignmentEdits(cfg.Config, change, choice)
		proposed := cfg.Config
		proposed.Roles = maps.Clone(cfg.Roles)
		maps.Copy(proposed.Roles, edits)
		for _, name := range config.TextRoleNames() {
			if proposed.ResolveRole(name).External() != cfg.ResolveRole(name).External() && cfg.Models.TextRoles()[name].Provider != "" {
				edits[name] = proposed.Roles[name]
			}
		}
		// Register the selected runtime only once, on the first named role.
		for _, name := range slices.Sorted(maps.Keys(edits)) {
			kind := ""
			if name == string(change.Roles[0]) {
				kind = register
			}
			var err error
			raw, err = config.EditAssignment(raw, name, edits[name], kind, proposed.ResolveRole(name).External())
			if err != nil {
				return nil, err
			}
		}
		if initial != nil && initial.ImageGeneration && cfg.Models.Image == (config.ModelSelection{}) && !cfg.Roles["image"].External() {
			return config.EditAssignment(raw, "image", config.Role{Runtime: choice.Runtime}, "", false)
		}
		return raw, nil
	}, func(cfg Options, next *ModelRoutes, client *llm.Client) error {
		c := next.Config
		for name, want := range edits {
			if c.Roles[name] != want {
				return recorderr.ErrConflict
			}
		}
		if c.Models != cfg.Models || !reflect.DeepEqual(c.Security, cfg.Security) || !maps.Equal(c.Secrets, cfg.Secrets) {
			return recorderr.ErrConflict
		}
		if err := s.checkProviders(cfg, c, v.ProviderID); err != nil {
			return err
		}
		for _, id := range config.TextRoleNames() {
			r := c.ResolveRole(id)
			if r.External() || (!slices.Contains(change.Roles, data.Role(id)) && r == cfg.ResolveRole(id)) {
				continue
			}
			b := c.BuiltinRole(id)
			p := c.ModelProviders[b.Provider]
			spec, ok := client.Model(b.Provider + "/" + b.Model)
			if !ok || p.APIKey == "" && !modelsettings.LocalText(p.Protocol, p.BaseURL) {
				return data.BuiltinUnavailable
			}
			if b.Thinking != "" && !slices.Contains(spec.Thinking, b.Thinking) {
				return data.UnsupportedThinking
			}
		}
		return next.inspectRoles(ctx, s.Catalogs.Load().Routes, change.Roles, initial)
	})
}
