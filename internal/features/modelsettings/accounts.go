package modelsettings

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"unicode"

	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type Vendor struct {
	Roles   []data.Role `json:"roles"`
	ID      string      `json:"id"`
	Name    string      `json:"name"`
	KeyHint string      `json:"keyHint,omitempty"`
	Custom  bool        `json:"custom"`
}

type Account struct {
	ID          string      `json:"id"`
	Vendor      string      `json:"vendor"`
	Name        string      `json:"name"`
	ConsoleURL  string      `json:"consoleUrl,omitempty"`
	ProviderIDs []string    `json:"providerIds"`
	HasKey      bool        `json:"hasKey"`
	Roles       []data.Role `json:"roles"`
	Editable    bool        `json:"editable"`
	Reason      string      `json:"reason,omitempty"`
	Quota       bool        `json:"quota"`
}

// Connection is internal to the configuration boundary. It is never part of a snapshot.
type Connection struct {
	ID, Name, Protocol, BaseURL, Voice string
	APIKey                             string `json:"-"`
	Models                             []string
	UsedBySecurity                     bool
	ReadOnly                           bool
}

func LocalText(protocol, base string) bool {
	return (protocol == "responses" || protocol == "chat_completions") && vendorFor(base).ID == "local"
}

type Configuration struct {
	BuiltinFrom    map[data.Role]string              `json:"-"`
	ReadLocal      func() data.LocalSpeech           `json:"-"`
	RuntimeSources []*RuntimeSource                  `json:"-"`
	BuiltinModel   func(string, string) RuntimeModel `json:"-"`
	Version        string                            `json:"-"`
	TextRoutes     []string                          `json:"-"`
	Snapshot
	Connections map[string]Connection `json:"-"`
	ReadOnly    string                `json:"-"`
	owners      map[string]string
	pending     map[string][]string
}

func Configure(snap Snapshot, connections map[string]Connection, readOnly string) Configuration {
	snap.Accounts = []Account{}
	snap.Vendors = []Vendor{}
	for _, v := range catalog {
		if v.Custom || len(v.Templates) > 0 {
			vendor := v.Vendor
			vendor.Roles = []data.Role{}
			if v.Custom {
				vendor.Roles = ProviderRoles("chat_completions")
			}
			for _, template := range v.Templates {
				for _, role := range ProviderRoles(template.Protocol) {
					if !slices.Contains(vendor.Roles, role) {
						vendor.Roles = append(vendor.Roles, role)
					}
				}
			}
			snap.Vendors = append(snap.Vendors, vendor)
		}
	}
	type group struct{ vendor, key string }
	index := map[group]int{}
	providerIndex := map[string]int{}
	owners := map[string]string{}
	names := map[string]int{}
	for _, id := range slices.Sorted(maps.Keys(connections)) {
		c := connections[id]
		v := vendorFor(c.BaseURL)
		g := group{v.ID, c.APIKey}
		i, ok := index[g]
		if !ok || c.APIKey == "" {
			i = len(snap.Accounts)
			index[g] = i
			name := v.Name
			if v.Custom {
				name = c.Name
				if name == "" {
					name = id
				}
			}
			names[name]++
			snap.Accounts = append(snap.Accounts, Account{ID: id, Vendor: v.ID, Name: name, ConsoleURL: v.Console, HasKey: c.APIKey != "", Roles: []data.Role{}, Quota: v.ID == "minimax", Editable: readOnly == "", Reason: readOnly})
		}
		providerIndex[id] = i
		a := &snap.Accounts[i]
		a.ProviderIDs = append(a.ProviderIDs, id)
		owners[id] = id
		if len(v.Hosts) > 0 {
			owners[id] = a.ID
		}
		if c.ReadOnly {
			a.Editable = false
			a.Reason = "连接由启动参数或环境变量指定"
		}
		if c.UsedBySecurity {
			a.Editable = false
			a.Reason = "安全检查正在使用此账号"
		}
	}
	for _, r := range snap.Roles {
		if i, ok := providerIndex[r.ProviderID]; ok {
			snap.Accounts[i].Roles = append(snap.Accounts[i].Roles, r.ID)
		}
	}
	for i := range snap.Accounts {
		a := &snap.Accounts[i]
		if names[a.Name] > 1 {
			a.Name += "（" + a.ID + "）"
		}
	}
	return Configuration{Snapshot: snap, Connections: connections, ReadOnly: readOnly, owners: owners}
}

func (c Configuration) account(id string) (Account, error) {
	for _, a := range c.Accounts {
		if a.ID == id {
			return a, nil
		}
	}
	return Account{}, recorderr.ErrNotFound
}

type Change struct {
	Presets map[data.Role]data.Selection
	Add     []Connection
	IDs     []string
	Key     *string
}

type SavedAccount struct {
	AccountID string   `json:"accountId"`
	Verified  bool     `json:"verified"`
	Settings  Snapshot `json:"settings"`
}

func (s *Service) writable(revision int64) (Configuration, error) {
	c := s.source.Current()
	if revision != c.Revision {
		return Configuration{}, recorderr.ErrConflict
	}
	if c.Revision == 0 || c.ReadOnly != "" {
		return Configuration{}, ErrUnavailable
	}
	return c, nil
}

func validString(v string) bool {
	return v != "" && strings.TrimSpace(v) == v && !strings.ContainsFunc(v, unicode.IsControl)
}

func (s *Service) Create(ctx context.Context, revision int64, in data.NewAccount) (SavedAccount, error) {
	c, err := s.writable(revision)
	if err != nil {
		return SavedAccount{}, err
	}
	i := slices.IndexFunc(catalog, func(v vendorSpec) bool { return v.ID == in.VendorID })
	if i < 0 {
		return SavedAccount{}, recorderr.ErrNotFound
	}
	v := catalog[i]
	if in.Models != nil && (!v.Custom || IsPreset(in.BaseURL)) {
		return SavedAccount{}, recorderr.ErrInvalid
	}
	templates := slices.Clone(v.Templates)
	if v.Custom {
		u, e := url.Parse(in.BaseURL)
		if !validString(in.Name) || !validString(in.BaseURL) || e != nil || u.Hostname() == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" || strings.Contains(in.BaseURL, "#") || (u.Scheme != "https" && !(u.Scheme == "http" && LocalText(in.Protocol, in.BaseURL))) || (in.Protocol != "chat_completions" && in.Protocol != "responses") {
			return SavedAccount{}, recorderr.ErrInvalid
		}
		templates = []Connection{{ID: "text", Name: in.Name, BaseURL: in.BaseURL, Protocol: in.Protocol}}
	} else if len(templates) == 0 || in.BaseURL != "" || in.Name != "" || in.Protocol != "" {
		return SavedAccount{}, recorderr.ErrInvalid
	}
	if !validString(in.APIKey) && !(in.APIKey == "" && v.Custom && LocalText(in.Protocol, in.BaseURL)) {
		return SavedAccount{}, recorderr.ErrInvalid
	}
	seen := map[string]bool{}
	for _, m := range in.Models {
		if !validString(m) || seen[m] || in.APIKey != "" && strings.Contains(m, in.APIKey) {
			return SavedAccount{}, recorderr.ErrInvalid
		}
		seen[m] = true
	}
	if in.APIKey != "" && strings.Contains(in.Name, in.APIKey) {
		return SavedAccount{}, recorderr.ErrInvalid
	}
	for i := range templates {
		p := &templates[i]
		// A new ID must not inherit usage from an account deleted earlier.
		prefix := v.ID + "_" + p.ID + "_"
		for {
			p.ID = prefix + recorderr.NewID()[:12]
			if _, ok := c.Connections[p.ID]; !ok {
				break
			}
		}
		if !v.Custom {
			p.Name = strings.TrimSpace(v.Name + " " + p.Name)
		}
		p.APIKey = in.APIKey
		if v.Custom {
			p.Models = in.Models
		}
	}
	return s.verifyAndSave(ctx, c, templates, Change{Add: templates})
}

func (s *Service) ReplaceKey(ctx context.Context, revision int64, id, key string) (SavedAccount, error) {
	c, err := s.writable(revision)
	if err != nil {
		return SavedAccount{}, err
	}
	a, err := c.account(id)
	if err != nil {
		return SavedAccount{}, err
	}
	if !a.Editable {
		return SavedAccount{}, ErrUnavailable
	}
	if !validString(key) {
		return SavedAccount{}, recorderr.ErrInvalid
	}
	var group []Connection
	for _, id := range a.ProviderIDs {
		p := c.Connections[id]
		p.APIKey = key
		group = append(group, p)
	}
	return s.verifyAndSave(ctx, c, group, Change{IDs: a.ProviderIDs, Key: &key})
}

func (s *Service) verifyAndSave(ctx context.Context, cfg Configuration, group []Connection, change Change) (SavedAccount, error) {
	// A custom group may have several different endpoints. Verify text first.
	if i := slices.IndexFunc(group, func(c Connection) bool { return c.Protocol == "responses" || c.Protocol == "chat_completions" }); i > 0 {
		group[0], group[i] = group[i], group[0]
	}
	// The verification read is also the first result for the new credentials.
	var probe *directory
	var probed string
	for _, p := range group {
		if probe = s.newDirectory(p); probe != nil {
			if err := probe.fetch(ctx); errors.Is(err, data.ErrInvalidKey) {
				return SavedAccount{}, data.ErrInvalidKey
			}
			if ctx.Err() != nil {
				return SavedAccount{}, ctx.Err()
			}
			probed = p.ID
			break
		}
	}
	verified := probe != nil && probe.failure == ""
	if len(change.Add) > 0 {
		change.Presets = cfg.presets(change.Add, probe)
	}
	next, err := s.edit(ctx, cfg.Revision, change, probed, probe)
	if err != nil {
		return SavedAccount{}, err
	}
	snap, err := s.snapshot(ctx, next, false)
	if err != nil {
		return SavedAccount{}, err
	}
	for _, a := range snap.Accounts {
		if slices.Contains(a.ProviderIDs, group[0].ID) {
			return SavedAccount{a.ID, verified, snap}, nil
		}
	}
	return SavedAccount{}, recorderr.ErrConflict
}

// Publish the new configuration and change directory ownership together.
// A probe can join an existing group whose first connection sorts before it.
func (s *Service) edit(ctx context.Context, revision int64, change Change, probed string, probe *directory) (Configuration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next, err := s.source.Edit(ctx, revision, change)
	if err != nil {
		return Configuration{}, err
	}
	for id := range s.directories {
		if next.owners[id] != id || slices.Contains(change.IDs, id) {
			delete(s.directories, id)
		}
	}
	for _, id := range change.IDs {
		delete(s.quotas, id)
	}
	if probe != nil {
		s.directories[next.owners[probed]] = probe
	}
	return next, nil
}

func (s *Service) Delete(ctx context.Context, revision int64, id string) (Snapshot, error) {
	c, err := s.writable(revision)
	if err != nil {
		return Snapshot{}, err
	}
	a, err := c.account(id)
	if err != nil {
		return Snapshot{}, err
	}
	roleNames := map[data.Role]string{
		data.Main: "主对话", data.Background: "后台任务", data.Summary: "摘要",
		"feed": "动态", "organize": "目标整理",
		data.Browser: "浏览", data.Speech: "听写", data.Call: "实时通话",
		data.Synthesis: "播报", data.Image: "图像生成", data.Video: "视频生成",
	}
	var refs []string
	for _, r := range a.Roles {
		refs = append(refs, roleNames[r])
	}
	for _, r := range c.Assignments {
		if r.Explicit.ModelID != "" && slices.Contains(a.ProviderIDs, r.Effective.ProviderID) && !slices.Contains(a.Roles, r.ID) {
			refs = append(refs, roleNames[r.ID])
		}
	}
	for _, id := range a.ProviderIDs {
		if c.Connections[id].UsedBySecurity {
			refs = append(refs, "安全检查")
			break
		}
	}
	if len(refs) > 0 {
		return Snapshot{}, fmt.Errorf("%w（%s）", data.ErrInUse, strings.Join(refs, "、"))
	}
	if !a.Editable {
		return Snapshot{}, ErrUnavailable
	}
	next, err := s.edit(ctx, revision, Change{IDs: a.ProviderIDs}, "", nil)
	if err != nil {
		return Snapshot{}, err
	}
	return s.snapshot(ctx, next, false)
}

// IncludeTemplates projects selectable connections without making them account
// edit targets. Only a selection writes the missing template to the file.
func (c *Configuration) IncludeTemplates(roles func(string) []data.Role) {
	if c.ReadOnly != "" {
		return
	}
	c.pending = map[string][]string{}
	for i := range c.Accounts {
		a := &c.Accounts[i]
		if !a.HasKey {
			continue
		}
		v := vendorFor(c.Connections[a.ID].BaseURL)
		var key string
		for _, id := range a.ProviderIDs {
			existing := c.Connections[id]
			if !existing.ReadOnly && existing.Protocol != "systemone" {
				key = existing.APIKey
				break
			}
		}
		if key == "" {
			continue
		}
		for _, t := range v.Templates {
			if slices.ContainsFunc(a.ProviderIDs, func(id string) bool { return c.Connections[id].Protocol == t.Protocol }) {
				continue
			}
			// The ID depends only on public names. Keep it stable across GETs.
			id := fmt.Sprintf("z_%s_%x", t.ID, sha256.Sum256([]byte(v.ID+"/"+a.ID)))[:32]
			if _, exists := c.Connections[id]; exists {
				continue
			}
			t.ID, t.Name, t.APIKey = id, strings.TrimSpace(v.Name+" "+t.Name), key
			c.Connections[id] = t
			c.owners[id] = a.ID
			c.pending[a.ID] = append(c.pending[a.ID], id)
			p := Provider{ID: id, Name: t.Name, Protocol: t.Protocol, Roles: roles(t.Protocol), Available: true, Models: []Candidate{}}
			if slices.Contains(p.Roles, data.Speech) {
				streaming := t.Protocol != "bailian-token-plan-asr"
				p.Streaming = &streaming
			}
			c.Providers = append(c.Providers, p)
			for j, r := range c.Roles {
				if slices.Contains(p.Roles, r.ID) {
					c.Roles[j].Editable = true
					c.Roles[j].Reason = ""
				}
			}
		}
	}
}
