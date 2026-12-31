package modelsettings

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

// Handles are stable within a configuration revision. Never project account
// labels, provider IDs, endpoints, runtime aliases or discovery error text.
type SetupModels struct {
	Revision   int64                    `json:"revision"`
	Roles      map[data.Role]*SetupRole `json:"roles"`
	Accounts   []SetupAccount           `json:"accounts"`
	Runtimes   []SetupRuntime           `json:"runtimes"`
	Candidates map[string][]string      `json:"candidates,omitempty"`
	Next       int                      `json:"next_offset,omitempty"`
	providers  map[string]string
	runtimes   map[string]string
}
type SetupValue struct {
	Provider string `json:"provider,omitempty"`
	Runtime  string `json:"runtime,omitempty"`
	Model    string `json:"model,omitempty"`
	Thinking string `json:"thinking,omitempty"`
}
type SetupRole struct {
	SetupValue
	Available    bool     `json:"available"`
	Explicit     bool     `json:"explicit"`
	Follows      string   `json:"follows,omitempty"`
	ThinkingFrom string   `json:"thinking_from,omitempty"`
	Options      []string `json:"options"`
	EmptyReason  string   `json:"empty_reason,omitempty"`
}
type SetupAccount struct {
	Vendor    string   `json:"vendor"`
	Providers []string `json:"providers"`
}
type SetupRuntime struct {
	ID        string `json:"runtime"`
	Type      string `json:"type"`
	State     string `json:"state"`
	Installed bool   `json:"installed"`
	LoggedIn  bool   `json:"logged_in"`
}

var modelID = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.:+-]*(/[a-zA-Z0-9_][a-zA-Z0-9_.:+-]*)?$`)

func safeModel(id string) string {
	if !PublicRuntimeValue(id) || !modelID.MatchString(id) || strings.HasPrefix(id, "sk-") {
		return ""
	}
	return id
}

func (cfg Configuration) usedByRole(id string) bool {
	for _, r := range cfg.Roles {
		if r.ProviderID == id && r.ModelID != "" {
			return true
		}
	}
	return slices.ContainsFunc(cfg.Assignments, func(a Assignment) bool {
		return a.Effective.ProviderID == id && a.Effective.ModelID != ""
	})
}

func (cfg Configuration) setupBase() SetupModels {
	out := SetupModels{Revision: cfg.Revision, Roles: map[data.Role]*SetupRole{}, Accounts: []SetupAccount{}, Runtimes: []SetupRuntime{}, providers: map[string]string{}, runtimes: map[string]string{}}
	names := map[string]string{}
	allowed := map[string]bool{}
	for _, a := range cfg.Accounts {
		ids := append(slices.Clone(a.ProviderIDs), cfg.pending[a.ID]...)
		protected := slices.ContainsFunc(a.ProviderIDs, func(id string) bool { return cfg.Connections[id].UsedBySecurity })
		account := SetupAccount{Vendor: a.Vendor}
		for _, id := range ids {
			c := cfg.Connections[id]
			if c.APIKey == "" && !LocalText(c.Protocol, c.BaseURL) {
				continue
			}
			handle := fmt.Sprintf("p%d", len(names)+1)
			names[id] = handle
			account.Providers = append(account.Providers, handle)
			// Selecting an existing role connection does not edit its account.
			// Never provision a new connection from a protected account.
			if protected && !slices.Contains(a.ProviderIDs, id) {
				continue
			}
			if c.UsedBySecurity && !cfg.usedByRole(id) {
				continue
			}
			allowed[id] = !c.ReadOnly
		}
		if len(account.Providers) > 0 {
			out.Accounts = append(out.Accounts, account)
		}
	}
	names[data.LocalProvider] = data.LocalProvider
	allowed[data.LocalProvider] = true
	for i, d := range cfg.RuntimeSources {
		out.runtimes[fmt.Sprintf("r%d", i+1)] = d.Name
	}
	// Derived text roles are visible for comparison, but have no setup targets.
	roles := slices.Clone(cfg.Roles)
	for _, a := range cfg.Assignments {
		if derivedRole(a.ID) {
			roles = append(roles, RoleStatus{ID: a.ID})
		}
	}
	for _, r := range roles {
		provider, model := r.ProviderID, r.ModelID
		state := &SetupRole{Available: r.Available, Options: []string{}}
		out.Roles[r.ID] = state
		editable := r.Editable
		for _, a := range cfg.Assignments {
			if a.ID != r.ID {
				continue
			}
			editable = a.Editable && !derivedRole(r.ID)
			v := a.Effective
			provider, model = v.ProviderID, v.ModelID
			state.Thinking = safeModel(v.Thinking)
			if v.Runtime == "builtin" {
				state.Follows = cfg.BuiltinFrom[a.ID]
			} else if a.InheritedFrom != "" {
				if a.Explicit.ModelID == "" {
					state.Follows = a.InheritedFrom
				}
				if a.Explicit.Thinking == "" {
					state.ThinkingFrom = a.InheritedFrom
				}
			}
			state.Available = false
			if v.Runtime == "builtin" {
				base := r.ID
				if derivedRole(base) {
					base = data.Background
				}
				state.Available = model != "" && slices.ContainsFunc(cfg.Providers, func(p Provider) bool {
					return p.ID == provider && p.Available && slices.Contains(p.Roles, base)
				})
			} else {
				for id, name := range out.runtimes {
					if name == v.Runtime {
						state.Runtime = id
						state.Available = true
					}
				}
			}
		}
		state.Provider, state.Model = names[provider], safeModel(model)
		state.Explicit = state.Follows == "" && (provider != "" || state.Runtime != "")
		if provider == data.LocalProvider && cfg.ReadLocal != nil {
			state.Available = cfg.ReadLocal().State == data.Ready || slices.ContainsFunc(cfg.Accounts, func(a Account) bool { return slices.Contains(a.Roles, data.Speech) })
		}
		switch {
		case derivedRole(r.ID):
			state.EmptyReason = "此岗位跟随其他岗位，不能单独设置"
			continue
		case cfg.ReadOnly != "" || cfg.Revision == 0:
			state.EmptyReason = "岗位配置只读，请检查配置文件和启动参数"
			continue
		case !editable:
			state.EmptyReason = "此岗位没有可用的模型连接"
			continue
		}
		for _, p := range cfg.Providers {
			if !p.Available || !allowed[p.ID] || !slices.Contains(p.Roles, r.ID) {
				continue
			}
			handle := names[p.ID]
			state.Options = append(state.Options, handle)
			out.providers[handle] = p.ID
		}
		for i := range cfg.RuntimeSources {
			if textRole(r.ID) || r.ID == data.Image {
				state.Options = append(state.Options, fmt.Sprintf("r%d", i+1))
			}
		}
	}
	return out
}
func derivedRole(r data.Role) bool { return r == "feed" || r == "organize" }
func textRole(r data.Role) bool    { return slices.Contains(ProviderRoles("responses"), r) }

// SetupRoles is the inexpensive, configuration-only view for chat context.
func (s *Service) SetupRoles() map[data.Role]*SetupRole { return s.source.Current().setupBase().Roles }

func runtimeSupports(r Runtime, role data.Role, model string) bool {
	if r.Status != "ready" || !r.LoggedIn {
		return false
	}
	if role == data.Image {
		return r.ImageGeneration && model == ""
	}
	return (textRole(role) || derivedRole(role)) && (model == "" || slices.ContainsFunc(r.Models, func(m RuntimeModel) bool { return m.ID == model }))
}
func (s *Service) SetupReady(ctx context.Context, id string) bool {
	cfg := s.source.Current()
	role := data.Role(id)
	info := cfg.setupBase().Roles[role]
	if info == nil || !info.Available {
		return false
	}
	if info.Runtime == "" {
		return true
	}
	for i, d := range cfg.RuntimeSources {
		if info.Runtime == fmt.Sprintf("r%d", i+1) {
			return runtimeSupports(d.read(ctx, time.Now(), false), role, info.Model)
		}
	}
	return false
}

func (s *Service) SetupStatus(ctx context.Context, role data.Role, offset int) (SetupModels, error) {
	return s.setupStatus(ctx, s.source.Current(), role, offset, "")
}

func (s *Service) setupStatus(ctx context.Context, cfg Configuration, role data.Role, offset int, want string) (SetupModels, error) {
	out := cfg.setupBase()
	if role != "" && out.Roles[role] == nil || offset < 0 || offset > 100000 || role == "" && offset != 0 {
		return SetupModels{}, record.ErrInvalid
	}
	started := time.Now()
	var wg sync.WaitGroup
	list := make([]Runtime, len(cfg.RuntimeSources))
	for i, d := range cfg.RuntimeSources {
		wg.Go(func() { list[i] = d.read(ctx, started, false) })
	}
	groups := map[string][]*Provider{}
	providers := slices.Clone(cfg.Providers)
	if role != "" {
		out.Candidates = map[string][]string{}
		for i := range providers {
			p := &providers[i]
			if p.ID == data.LocalProvider || !slices.Contains(p.Roles, role) {
				continue
			}
			for _, h := range out.Roles[role].Options {
				if out.providers[h] == p.ID {
					owner := cfg.owners[p.ID]
					groups[owner] = append(groups[owner], p)
				}
			}
		}
		for _, group := range groups {
			wg.Go(func() { s.fill(ctx, cfg, group, started, false, "") })
		}
	}
	wg.Wait()
	const page = 24
	add := func(h string, models []string) {
		if want != "" {
			// Source resolution must consider the entire directory, including later pages.
			if slices.Contains(models, want) {
				out.Candidates[h] = []string{want}
			}
			return
		}
		models = slices.DeleteFunc(models, func(id string) bool { return safeModel(id) == "" })
		if len(models) > offset+page {
			out.Next = offset + page
		}
		out.Candidates[h] = models[min(offset, len(models)):min(offset+page, len(models))]
	}
	for i, r := range list {
		h := fmt.Sprintf("r%d", i+1)
		out.Runtimes = append(out.Runtimes, SetupRuntime{h, r.Type, r.Status, r.Installed, r.LoggedIn})
		for id, v := range out.Roles {
			if v.Runtime == h {
				v.Available = runtimeSupports(r, id, v.Model)
			}
			if !runtimeSupports(r, id, "") {
				v.Options = slices.DeleteFunc(v.Options, func(opt string) bool { return opt == h })
			}
		}
		if role != "" && slices.Contains(out.Roles[role].Options, h) {
			ids := []string{}
			if role != data.Image {
				for _, m := range r.Models {
					ids = append(ids, m.ID)
				}
			}
			add(h, ids)
		}
	}
	if role != "" {
		for _, h := range out.Roles[role].Options {
			for _, p := range providers {
				if p.ID != out.providers[h] {
					continue
				}
				ids := []string{}
				for _, m := range p.Models {
					ids = append(ids, m.ID)
				}
				add(h, ids)
			}
		}
	}
	if role != "" && want == "" {
		v := out.Roles[role]
		switch {
		case v.EmptyReason != "":
		case len(v.Options) == 0:
			v.EmptyReason = "没有可选来源，请检查岗位兼容性、连接权限和本机运行时登录状态"
		case role == data.Image && slices.ContainsFunc(v.Options, func(h string) bool { return out.runtimes[h] != "" }):
			// Image runtimes are selectable without a model ID.
		case !slices.ContainsFunc(v.Options, func(h string) bool { return len(out.Candidates[h]) > 0 }):
			v.EmptyReason = "模型目录未返回可选模型，请检查连接和目录状态"
			if offset > 0 {
				v.EmptyReason = "本页没有候选模型，请从第一页查询"
			}
		}
	}
	return out, ctx.Err()
}

type SetupChoice struct {
	Revision                 int64
	Roles                    []data.Role
	Provider, Runtime, Model string
}

// A plan keeps the handles and effective values of the revision used for approval.
type SetupPlan struct {
	SetupChoice
	cfg    Configuration
	target data.Selection
}

type SetupSourceError struct {
	Role    data.Role
	Options []string
}

func (e *SetupSourceError) Error() string { return "no unique model source for " + string(e.Role) }

func (s *Service) SetupSelection(ctx context.Context, v SetupChoice) (SetupPlan, error) {
	cfg, err := s.writable(v.Revision)
	if err != nil {
		return SetupPlan{}, err
	}
	if len(v.Roles) == 0 || v.Provider != "" && v.Runtime != "" || safeModel(v.Model) != v.Model {
		return SetupPlan{}, record.ErrInvalid
	}
	view := cfg.setupBase()
	var roles []data.Role
	for _, role := range v.Roles {
		if view.Roles[role] == nil || derivedRole(role) {
			return SetupPlan{}, record.ErrInvalid
		}
		if !slices.Contains(roles, role) {
			roles = append(roles, role)
		}
	}
	v.Roles = roles
	if v.Provider == "" && v.Runtime == "" {
		if v.Model == "" {
			return SetupPlan{}, record.ErrInvalid
		}
		view, err = s.setupStatus(ctx, cfg, roles[0], 0, v.Model)
		if err != nil {
			return SetupPlan{}, err
		}
		var options []string
		for _, h := range view.Roles[roles[0]].Options {
			if slices.Contains(view.Candidates[h], v.Model) {
				options = append(options, h)
			}
		}
		for _, role := range roles {
			options = slices.DeleteFunc(options, func(h string) bool { return !slices.Contains(view.Roles[role].Options, h) })
			if len(options) == 0 {
				return SetupPlan{}, &SetupSourceError{Role: role}
			}
		}
		if len(options) > 1 {
			return SetupPlan{}, &SetupSourceError{Options: options}
		}
		if view.runtimes[options[0]] != "" {
			v.Runtime = options[0]
		} else {
			v.Provider = options[0]
		}
	}
	target := data.Selection{Runtime: view.runtimes[v.Runtime], ProviderID: view.providers[v.Provider], ModelID: v.Model}
	for _, role := range roles {
		if !slices.Contains(view.Roles[role].Options, v.Provider+v.Runtime) {
			return SetupPlan{}, &SetupSourceError{Role: role}
		}
		if v.Provider != "" {
			if target.ProviderID == "" || v.Model == "" || s.checkCandidate(ctx, cfg, role, target.ProviderID, v.Model) != nil {
				return SetupPlan{}, &SetupSourceError{Role: role}
			}
			target.Runtime = "builtin"
		} else if target.Runtime == "" || (role == data.Image) != (v.Model == "") || !slices.ContainsFunc(cfg.RuntimeSources, func(d *RuntimeSource) bool {
			return d.Name == target.Runtime && runtimeSupports(d.read(ctx, time.Now(), false), role, v.Model)
		}) {
			return SetupPlan{}, &SetupSourceError{Role: role}
		}
	}
	return SetupPlan{SetupChoice: v, cfg: cfg, target: target}, nil
}

type SetupResult struct {
	Revision int64                    `json:"revision"`
	Before   map[data.Role]SetupValue `json:"before"`
	After    map[data.Role]SetupValue `json:"after"`
	Changed  []data.Role              `json:"changed"`
}

func (cfg Configuration) setupValues() map[data.Role]SetupValue {
	out := make(map[data.Role]SetupValue)
	for id, role := range cfg.setupBase().Roles {
		out[id] = role.SetupValue
	}
	return out
}

func (s *Service) SetupSet(ctx context.Context, plan SetupPlan) (SetupResult, error) {
	if len(plan.Roles) == 0 || plan.cfg.Revision == 0 || plan.Revision != plan.cfg.Revision {
		return SetupResult{}, record.ErrInvalid
	}
	var next Configuration
	var err error
	if plan.Runtime != "" || textRole(plan.Roles[0]) {
		next, err = s.source.Assign(ctx, plan.Revision, AssignmentChange{Roles: plan.Roles, Selection: plan.target, KeepOthers: true})
	} else {
		// Each media provider supports just one role.
		next, err = s.source.Save(ctx, plan.Roles[0], plan.target.ProviderID, plan.Model, plan.Revision)
	}
	if err != nil {
		return SetupResult{}, err
	}
	result := SetupResult{Revision: next.Revision, Before: plan.cfg.setupValues(), After: next.setupValues(), Changed: []data.Role{}}
	for _, role := range plan.Roles {
		if result.Before[role] != result.After[role] {
			result.Changed = append(result.Changed, role)
		}
	}
	return result, nil
}
