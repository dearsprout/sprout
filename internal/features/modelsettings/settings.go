package modelsettings

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

var ErrUnavailable = errors.New("岗位或提供商不可用")

type Snapshot struct {
	LocalSpeech *data.LocalSpeech `json:"localSpeech,omitempty"`
	Assignments []Assignment      `json:"assignments"`
	Runtimes    []Runtime         `json:"runtimes,omitempty"`
	Revision    int64             `json:"revision"`
	Status      string            `json:"status"`
	Roles       []RoleStatus      `json:"roles"`
	Providers   []Provider        `json:"providers"`
	Accounts    []Account         `json:"accounts"`
	Vendors     []Vendor          `json:"vendors"`
}

type Candidate struct {
	ID string `json:"id"`
}
type Provider struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	Protocol  string      `json:"protocol"`
	Roles     []data.Role `json:"roles"`
	Available bool        `json:"available"`
	Reason    string      `json:"reason,omitempty"`
	Models    []Candidate `json:"models"`
	Error     string      `json:"error,omitempty"`
	Streaming *bool       `json:"streaming,omitempty"`
}
type RoleStatus struct {
	ID         data.Role `json:"id"`
	ProviderID string    `json:"providerId"`
	ModelID    string    `json:"modelId"`
	Available  bool      `json:"available"`
	Editable   bool      `json:"editable"`
	Reason     string    `json:"reason,omitempty"`
}

// Source returns an immutable configuration and its public projection for one
// generation. Save checks the revision again at the file boundary.
type Source interface {
	ChangeLocalSpeech(context.Context, int64, data.LocalChange) (data.LocalSpeech, error)
	Current() Configuration
	Assign(context.Context, int64, AssignmentChange) (Configuration, error)
	Save(context.Context, data.Role, string, string, int64) (Configuration, error)
	Edit(context.Context, int64, Change) (Configuration, error)
}

type ListModels func(context.Context) ([]string, error)

// DirectoryFor supplies the same directory reader for discovery and key validation.
type DirectoryFor func(endpoint, key string) ListModels
type directory struct {
	key     string
	mu      sync.Mutex
	list    ListModels
	fetched time.Time
	ids     []string
	failure string
}
type Service struct {
	RefreshCapabilities func(context.Context, string, string) bool
	refreshMu           sync.Mutex
	lastRefresh         time.Time
	source              Source
	usage               UsageRepository
	directoryFor        DirectoryFor
	readQuota           QuotaReader
	mu                  sync.Mutex
	directories         map[string]*directory
	quotas              map[string]*quotaEntry
}

func New(source Source, directoryFor DirectoryFor, usage UsageRepository, quota QuotaReader) *Service {
	return &Service{source: source, directoryFor: directoryFor, usage: usage, readQuota: quota, directories: map[string]*directory{}, quotas: map[string]*quotaEntry{}}
}

func directoryEndpoint(c Connection) string {
	if c.Protocol == "systemone" {
		return ""
	}
	if v := vendorFor(c.BaseURL); len(v.Hosts) > 0 {
		return v.Directory
	}
	u, err := url.Parse(c.BaseURL)
	if err != nil || u.Host == "" {
		return ""
	}
	u.Path = strings.TrimRight(u.Path, "/")
	switch c.Protocol {
	case "chat_completions", "responses":
	case "openai-asr", "openai-realtime":
		switch u.Scheme {
		case "ws":
			u.Scheme = "http"
		case "wss":
			u.Scheme = "https"
		default:
			return ""
		}
		u.Path = strings.TrimSuffix(u.Path, "/realtime")
	default:
		return ""
	}
	u.Path += "/models"
	u.RawPath = ""
	return u.String()
}

func (s *Service) newDirectory(c Connection) *directory {
	endpoint := directoryEndpoint(c)
	if endpoint == "" {
		return nil
	}
	list := s.directoryFor(endpoint, c.APIKey)
	if list == nil {
		return nil
	}
	return &directory{key: c.APIKey, list: list}
}

func (s *Service) directory(cfg Configuration, id string) *directory {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := cfg.Connections[id]
	owner := cfg.owners[id]
	if d := s.directories[owner]; d != nil && d.key == c.APIKey {
		return d
	}
	d := s.newDirectory(c)
	// A reader of an old snapshot must never repopulate a retired account.
	if d != nil && cfg.Revision == s.source.Current().Revision {
		s.directories[owner] = d
	}
	return d
}

func (d *directory) fetch(ctx context.Context) error {
	query, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	ids, err := d.list(query)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	d.fetched = time.Now()
	d.ids, d.failure = slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return d.key != "" && strings.Contains(id, d.key) }), ""
	if err != nil {
		d.ids = nil
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			d.failure = "查询模型目录超时"
		case errors.Is(err, data.ErrInvalidKey):
			d.failure = data.ErrInvalidKey.Error()
		case errors.Is(err, data.ErrListUnsupported):
			d.failure = data.ErrListUnsupported.Error()
		default:
			d.failure = "模型目录查询失败"
		}
	}
	return err
}

// All projections in one request share the same start time. A concurrent
// forced refresh that finished after this request began already satisfies it.
func (d *directory) read(ctx context.Context, started time.Time, force bool, want string) ([]string, string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	expired := d.fetched.IsZero() || started.Sub(d.fetched) >= time.Minute
	missing := want != "" && d.failure == "" && !slices.Contains(d.ids, want)
	if ctx.Err() == nil && (expired || started.After(d.fetched) && (force || missing)) {
		d.fetch(ctx)
	}
	return d.ids, d.failure
}

func (s *Service) fill(ctx context.Context, cfg Configuration, group []*Provider, started time.Time, force bool, want string) {
	first := group[0]
	v := vendorFor(cfg.Connections[first.ID].BaseURL)
	ids := v.Builtin
	var failure string
	if first.Available {
		if d := s.directory(cfg, first.ID); d != nil {
			ids, failure = d.read(ctx, started, force, want)
			if failure == "" {
				ids = slices.Clone(ids)
				slices.Sort(ids)
			} else {
				ids = v.Builtin
			}
		}
	}
	for _, p := range group {
		p.Error = failure
		if p.Protocol == "bailian-token-plan-video" || p.Protocol == "bailian-token-plan-image" || p.Protocol == "image_generation" {
			// Text directories may omit all asynchronous and image endpoints.
			p.addCandidates(v, v.Builtin)
		}
		p.addCandidates(v, ids)
	}
}

func (p *Provider) addCandidates(v vendorSpec, ids []string) {
	// Configured choices always survive filtering, even if the vendor drops one.
	seen := map[string]bool{}
	for _, m := range p.Models {
		seen[m.ID] = true
	}
	p.Models = slices.Clone(p.Models)
	for _, id := range ids {
		if !seen[id] && v.accepts(p.Protocol, id) {
			p.Models = append(p.Models, Candidate{id})
			seen[id] = true
		}
	}
}

func (s *Service) snapshot(ctx context.Context, cfg Configuration, force bool) (Snapshot, error) {
	started := time.Now()
	snap := cfg.Snapshot
	snap.Status = "applied"
	if cfg.ReadLocal != nil {
		status := cfg.ReadLocal()
		snap.LocalSpeech = &status
	}
	snap.Accounts = slices.Clone(snap.Accounts)
	for i, a := range snap.Accounts {
		snap.Accounts[i].ProviderIDs = append(slices.Clone(a.ProviderIDs), cfg.pending[a.ID]...)
	}
	snap.Providers = slices.Clone(snap.Providers)
	groups := make(map[string][]*Provider)
	for i := range snap.Providers {
		p := &snap.Providers[i]
		if p.ID == data.LocalProvider {
			continue
		}
		owner := cfg.owners[p.ID]
		groups[owner] = append(groups[owner], p)
	}
	var wg sync.WaitGroup
	for _, group := range groups {
		wg.Go(func() { s.fill(ctx, cfg, group, started, force, "") })
	}
	wg.Wait()
	return snap, ctx.Err()
}
func (s *Service) refresh(ctx context.Context, base, model string) {
	if s.RefreshCapabilities == nil {
		return
	}
	started := time.Now()
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	if started.Before(s.lastRefresh) || model != "" && time.Since(s.lastRefresh) < 24*time.Hour {
		return
	}
	if s.RefreshCapabilities(ctx, base, model) {
		s.lastRefresh = time.Now()
	}
}
func (s *Service) Snapshot(ctx context.Context, force bool) (Snapshot, error) {
	if force {
		s.refresh(ctx, "", "")
	}
	return s.snapshot(ctx, s.source.Current(), force)
}
func (s *Service) Set(ctx context.Context, role data.Role, provider, model string, revision int64) (Snapshot, error) {
	next, err := s.setSelection(ctx, role, provider, model, revision)
	if err != nil {
		return Snapshot{}, err
	}
	return s.snapshot(ctx, next, false)
}

func (s *Service) setSelection(ctx context.Context, role data.Role, provider, model string, revision int64) (Configuration, error) {
	snap := s.source.Current()
	if revision != snap.Revision {
		return Configuration{}, recorderr.ErrConflict
	}
	if err := s.checkCandidate(ctx, snap, role, provider, model); err != nil {
		return Configuration{}, err
	}
	next, err := s.source.Save(ctx, role, provider, model, revision)
	if err != nil {
		return Configuration{}, err
	}
	return next, nil
}
func (s *Service) checkCandidate(ctx context.Context, snap Configuration, role data.Role, provider, model string) error {
	i := slices.IndexFunc(snap.Roles, func(r RoleStatus) bool { return r.ID == role })
	j := slices.IndexFunc(snap.Providers, func(p Provider) bool { return p.ID == provider })
	if i < 0 || j < 0 {
		return recorderr.ErrNotFound
	}
	p := snap.Providers[j]
	if provider == data.LocalProvider {
		if !p.Available {
			return data.ErrLocalUnsupported
		}
		if role != data.Speech || model != data.LocalModel {
			return recorderr.ErrInvalid
		}
	}
	if !snap.Roles[i].Editable || !p.Available {
		return ErrUnavailable
	}
	if !slices.Contains(p.Roles, role) {
		return fmt.Errorf("%w: 提供商协议与岗位不匹配", recorderr.ErrInvalid)
	}
	if !slices.Contains(p.Models, Candidate{model}) {
		s.fill(ctx, snap, []*Provider{&p}, time.Now(), false, model)
		if err := ctx.Err(); err != nil {
			return err
		}
		if !slices.Contains(p.Models, Candidate{model}) {
			if p.Error != "" {
				return data.ErrDirectoryUnavailable
			}
			return fmt.Errorf("%w: 该提供商的目录中没有此模型", recorderr.ErrInvalid)
		}
	}
	c := snap.Connections[provider]
	if (c.Protocol == "chat_completions" || c.Protocol == "responses") && PublicProvider(c.BaseURL) != "" && !HasPresetCapabilities(c.BaseURL, model) {
		s.refresh(ctx, c.BaseURL, model)
	}
	return nil
}
func (s *Service) TextModels() []string {
	current := s.source.Current()
	if current.TextRoutes != nil {
		return slices.Clone(current.TextRoutes)
	}
	var ids []string
	for _, r := range current.Roles {
		switch r.ID {
		case data.Main, data.Background, data.Summary:
			if r.ModelID != "" && !slices.Contains(ids, r.ModelID) {
				ids = append(ids, r.ModelID)
			}
		}
	}
	return ids
}

func (s *Service) CallChoice(ctx context.Context) (string, string, error) {
	for _, r := range s.source.Current().Roles {
		if r.ID == data.Call && r.Available {
			return r.ProviderID, r.ModelID, nil
		}
	}
	return "", "", nil
}
