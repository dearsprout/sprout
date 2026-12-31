package modelsettings

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/redact"
)

type AssignmentChange struct {
	Roles      []data.Role
	Selection  data.Selection
	KeepOthers bool
	Initial    *Runtime
}

type Assignment struct {
	ID            data.Role      `json:"id"`
	Parent        string         `json:"parent,omitempty"`
	Explicit      data.Selection `json:"explicit"`
	Effective     data.Selection `json:"effective"`
	InheritedFrom string         `json:"inheritedFrom,omitempty"`
	Editable      bool           `json:"editable"`
}

type RuntimeModel struct {
	Default    bool     `json:"-"`
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	ProviderID string   `json:"providerId,omitempty"`
	ImageInput bool     `json:"imageInput"`
	Thinking   []string `json:"thinking" wire:"nullable"` // null = unknown, [] = no selectable levels
}
type RuntimeWindow struct {
	ID          string     `json:"id"`
	UsedPercent int        `json:"usedPercent"`
	Minutes     int        `json:"minutes"`
	ResetsAt    *time.Time `json:"resetsAt,omitempty"`
}
type Runtime struct {
	Name                  string          `json:"name"`
	Type                  string          `json:"type"`
	ImageGeneration       bool            `json:"imageGeneration"`
	ImageGenerationReason string          `json:"imageGenerationReason,omitempty"`
	Installed             bool            `json:"installed"`
	Version               string          `json:"version"`
	LoggedIn              bool            `json:"loggedIn"`
	Status                string          `json:"status"`
	Models                []RuntimeModel  `json:"models"`
	Windows               []RuntimeWindow `json:"windows"`
	Paused                bool            `json:"paused"`
	ResumeAt              *time.Time      `json:"resumeAt,omitempty"`
	Roles                 []data.Role     `json:"roles"`
}

type RuntimeSource struct {
	Name, Type string
	Inspect    func(context.Context, string, bool) Runtime
	ResumeAt   func() *time.Time
	mu         sync.Mutex
	fetched    time.Time
	cached     Runtime
}

func PublicRuntimeValue(s string) bool {
	return len(s) <= 256 && validString(s) && !strings.ContainsAny(s, "@\\") && !strings.HasPrefix(s, "/") && !strings.Contains(s, "://") && !strings.Contains(s, "/Users/") && redact.Log(s) == s
}

func (d *RuntimeSource) Probe(ctx context.Context, model string, quota bool) Runtime {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	r := d.Inspect(ctx, model, quota)
	r.Name, r.Type = d.Name, d.Type
	return r
}

// A manual refresh overlapping a completed query reuses that query. Pauses
// are read live, independent of the CLI directory lifetime.
func (d *RuntimeSource) read(ctx context.Context, started time.Time, force bool) Runtime {
	d.mu.Lock()
	defer d.mu.Unlock()
	if ctx.Err() == nil && (started.Sub(d.fetched) >= 30*time.Second || force && started.After(d.fetched)) {
		r := d.Probe(ctx, "", true)
		if ctx.Err() == nil {
			d.cached, d.fetched = r, time.Now()
		}
	}
	r := d.cached
	if d.ResumeAt != nil {
		r.ResumeAt = d.ResumeAt()
		r.Paused = r.ResumeAt != nil
	}
	return r
}

func (r Runtime) Find(id string) (RuntimeModel, error) {
	if r.Status != "ready" {
		return RuntimeModel{}, data.RuntimeError(r.Status)
	}
	for _, m := range r.Models {
		if m.ID == id {
			return m, nil
		}
	}
	return RuntimeModel{}, data.UnknownModel
}

func (m RuntimeModel) Check(thinking string) error {
	if thinking == "" || thinking == "default" {
		return nil
	}
	if m.Thinking == nil {
		return data.UnknownThinking
	}
	if !slices.Contains(m.Thinking, thinking) {
		return data.UnsupportedThinking
	}
	return nil
}

func (s *Service) RuntimeSnapshot(ctx context.Context, force bool) (Snapshot, error) {
	if force {
		s.refresh(ctx, "", "")
	}
	return s.runtimeSnapshot(ctx, s.source.Current(), force)
}
func (s *Service) runtimeSnapshot(ctx context.Context, cfg Configuration, force bool) (Snapshot, error) {
	started := time.Now()
	list := make([]Runtime, len(cfg.RuntimeSources)+1)
	var wg sync.WaitGroup
	for i, d := range cfg.RuntimeSources {
		wg.Go(func() { list[i+1] = d.read(ctx, started, force) })
	}
	snap, err := s.snapshot(ctx, cfg, force)
	wg.Wait()
	if err != nil {
		return Snapshot{}, err
	}
	builtin := Runtime{Name: "builtin", ImageGenerationReason: "请通过图片服务连接选择模型", Type: "builtin", Status: "ready", Installed: true, LoggedIn: true, Version: cfg.Version, Roles: []data.Role{}, Models: []RuntimeModel{}, Windows: []RuntimeWindow{}}
	for _, p := range snap.Providers {
		if p.Available && slices.Contains(p.Roles, data.Main) {
			for _, m := range p.Models {
				builtin.Models = append(builtin.Models, cfg.BuiltinModel(p.ID, m.ID))
			}
		}
	}
	if len(builtin.Models) == 0 {
		builtin.Status = string(data.BuiltinUnavailable)
	}
	list[0] = builtin
	for i := range list {
		for _, a := range snap.Assignments {
			if a.Effective.Runtime == list[i].Name {
				list[i].Roles = append(list[i].Roles, a.ID)
			}
		}
	}
	snap.Runtimes = list
	return snap, ctx.Err()
}

func (s *Service) RuntimeModel(ctx context.Context, name, id string) (RuntimeModel, error) {
	if !PublicRuntimeValue(id) {
		return RuntimeModel{}, recorderr.ErrInvalid
	}
	for _, d := range s.source.Current().RuntimeSources {
		if d.Name == name {
			return d.Probe(ctx, id, false).Find(id)
		}
	}
	return RuntimeModel{}, recorderr.ErrNotFound
}

func (s *Service) Assign(ctx context.Context, revision int64, role data.Role, v data.Selection) (Snapshot, error) {
	next, err := s.assignSelection(ctx, revision, role, v)
	if err != nil {
		return Snapshot{}, err
	}
	return s.snapshot(ctx, next, false)
}

func (s *Service) assignSelection(ctx context.Context, revision int64, role data.Role, v data.Selection) (Configuration, error) {
	cfg, err := s.writable(revision)
	if err != nil {
		return Configuration{}, err
	}
	i := slices.IndexFunc(cfg.Assignments, func(a Assignment) bool { return a.ID == role })
	if i < 0 {
		return Configuration{}, recorderr.ErrNotFound
	}
	if v.ModelID != "" && !PublicRuntimeValue(v.ModelID) || v.Thinking != "" && !PublicRuntimeValue(v.Thinking) {
		return Configuration{}, recorderr.ErrInvalid
	}
	runtime := v.Runtime
	if runtime == "" {
		runtime = "builtin"
		for _, a := range cfg.Assignments {
			if string(a.ID) == cfg.Assignments[i].Parent {
				runtime = a.Effective.Runtime
			}
		}
	}
	if role == data.Image && (v.ProviderID != "" || v.ModelID != "" || v.Thinking != "") {
		return Configuration{}, recorderr.ErrInvalid
	}
	if runtime == "builtin" && role != data.Image {
		provider, model := v.ProviderID, v.ModelID
		if provider == "" && model == "" {
			base := role
			if role == "feed" || role == "organize" {
				base = data.Background
			}
			for _, r := range cfg.Roles {
				if r.ID == base && r.Available {
					provider, model = r.ProviderID, r.ModelID
				}
			}
			if provider == "" {
				return Configuration{}, data.BuiltinUnavailable
			}
		} else if v.Runtime != "builtin" || provider == "" || model == "" {
			return Configuration{}, recorderr.ErrInvalid
		} else if err := s.checkCandidate(ctx, cfg, data.Main, provider, model); err != nil {
			if errors.Is(err, recorderr.ErrInvalid) {
				return Configuration{}, data.UnknownModel
			}
			return Configuration{}, err
		}
		if err := s.source.Current().BuiltinModel(provider, model).Check(v.Thinking); err != nil {
			return Configuration{}, err
		}
	} else if runtime != "builtin" {
		if v.ProviderID != "" {
			return Configuration{}, recorderr.ErrInvalid
		}
		if !slices.ContainsFunc(cfg.RuntimeSources, func(d *RuntimeSource) bool { return d.Name == runtime }) {
			return Configuration{}, recorderr.ErrNotFound
		}
	}
	next, err := s.source.Assign(ctx, revision, AssignmentChange{Roles: []data.Role{role}, Selection: v})
	if err != nil {
		return Configuration{}, err
	}
	return next, nil
}

// Onboard performs discovery outside the configuration lock. Assign rechecks
// the revision and validates all inherited routes against this same probe.
func (s *Service) Onboard(ctx context.Context, revision int64, name string) (Snapshot, error) {
	cfg, err := s.writable(revision)
	if err != nil {
		return Snapshot{}, err
	}
	if !slices.Contains([]string{"codex", "qoder", "antigravity"}, name) {
		return Snapshot{}, recorderr.ErrInvalid
	}
	var main data.Selection
	for _, a := range cfg.Assignments {
		if a.ID == data.Main {
			main = a.Effective
		}
	}
	if main.Runtime == "builtin" && main.ModelID != "" && slices.ContainsFunc(cfg.Providers, func(p Provider) bool {
		return p.ID == main.ProviderID && p.Available && slices.Contains(p.Roles, data.Main)
	}) {
		return Snapshot{}, recorderr.ErrConflict
	}
	var target *RuntimeSource
	for _, source := range cfg.RuntimeSources {
		if source.Name == name {
			target = source
		}
		if source.Name == main.Runtime && main.ModelID != "" {
			current := source.Probe(ctx, "", false)
			if _, err := current.Find(main.ModelID); err == nil {
				return Snapshot{}, recorderr.ErrConflict
			}
			if source.Name == name && current.Status != "ready" {
				return Snapshot{}, data.RuntimeError(current.Status)
			}
		}
	}
	if target == nil {
		return Snapshot{}, recorderr.ErrNotFound
	}
	status := target.Probe(ctx, "", false)
	if status.Status != "ready" {
		return Snapshot{}, data.RuntimeError(status.Status)
	}
	if len(status.Models) == 0 {
		return Snapshot{}, data.UnknownModel
	}
	choice := status.Models[0]
	for _, m := range status.Models {
		if m.Default {
			choice = m
			break
		}
	}
	next, err := s.source.Assign(ctx, revision, AssignmentChange{Roles: []data.Role{data.Main}, Selection: data.Selection{Runtime: target.Name, ModelID: choice.ID}, Initial: &status})
	if err != nil {
		return Snapshot{}, err
	}
	return s.runtimeSnapshot(ctx, next, false)
}
