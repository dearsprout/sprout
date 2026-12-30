package skill

import recorderr "github.com/dearsprout/sprout/internal/shared/record"

import (
	"context"
	"errors"
	"slices"
	"strings"
)

var ErrUnavailable = errors.New("a skill used by this work is disabled, changed, or missing permission")

const localResources = "local_resources"

type Capability struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

var localResourcesCapability = Capability{
	ID:          localResources,
	Name:        "Read local skill materials",
	Description: "Read this skill's instructions and its versioned text attachments.",
}

type Grant struct {
	Capability
	Status string `json:"status"`
	Scope  string `json:"scope"`
}

type View struct {
	Sources              []Source `json:"sources"`
	IncludeInPrompt      bool     `json:"includeInPrompt"`
	Category             string   `json:"category,omitempty"`
	Amends               string   `json:"amends,omitempty"`
	ID                   string   `json:"id"`
	Name                 string   `json:"name"`
	Description          string   `json:"description"`
	Version              string   `json:"version"`
	Installed            bool     `json:"installed"`
	Enabled              bool     `json:"enabled"`
	Editable             bool     `json:"editable"`
	Available            bool     `json:"available"`
	Reason               string   `json:"reason,omitempty"`
	Scope                string   `json:"scope"`
	Revision             int64    `json:"revision"`
	RequiredCapabilities []Grant  `json:"requiredCapabilities"`
}

type Policy struct {
	Enabled      bool
	Revision     int64
	GrantVersion string
	Grants       []string
}

type PolicyStore interface {
	SkillPolicies(context.Context) (map[string]Policy, error)
	SkillPolicy(context.Context, string) (Policy, error)
	SaveSkillPolicy(context.Context, string, Policy, int64) (Policy, error)
}

// Catalog joins immutable installed content with live, instance-wide settings.
// Its zero value represents an empty catalog.
type Catalog struct {
	current func() []Skill
	items   []Skill
	store   PolicyStore
}

func NewCatalog(items []Skill, store PolicyStore) *Catalog {
	return &Catalog{items: slices.Clone(items), store: store}
}

func (c *Catalog) find(id string) (Skill, error) {
	for _, item := range c.snapshotItems() {
		if item.ID == id {
			return item, nil
		}
	}
	return Skill{}, recorderr.ErrNotFound
}

func (c *Catalog) policies(ctx context.Context) (map[string]Policy, error) {
	if len(c.snapshotItems()) == 0 {
		return nil, nil
	}
	return c.store.SkillPolicies(ctx)
}

func storedPolicy(policies map[string]Policy, id string) Policy {
	if policy, exists := policies[id]; exists {
		return policy
	}
	return Policy{Enabled: true}
}

func (s Skill) permits(policy Policy) bool {
	return s.problem == "" && policy.Enabled && (!s.requiresLocalResources || s.hasLocalResourcesGrant(policy))
}

func (s Skill) hasLocalResourcesGrant(policy Policy) bool {
	return policy.GrantVersion == s.Version && slices.Contains(policy.Grants, localResources)
}

func (c *Catalog) baseAvailable(item Skill, policies map[string]Policy) bool {
	if item.Amends == "" {
		return true
	}
	base, err := c.find(item.Amends)
	return err == nil && base.Amends == "" && base.permits(storedPolicy(policies, base.ID)) &&
		base.mainDigest == item.reviewedRevision && base.researchMainCurrent() == nil
}

func (c *Catalog) view(item Skill, policies map[string]Policy) View {
	view := item.view(storedPolicy(policies, item.ID))
	if view.Available && !c.baseAvailable(item, policies) {
		view.Available, view.Reason = false, "amendment_base_unavailable"
	}
	return view
}

func (s Skill) view(policy Policy) View {
	result := View{
		ID: s.ID, Name: s.Name, Description: s.Description, Version: s.Version, Installed: true,
		Enabled: policy.Enabled, Editable: s.problem == "", Available: s.permits(policy), Scope: "instance",
		Revision: policy.Revision, RequiredCapabilities: []Grant{},
		Sources: s.sources, IncludeInPrompt: !s.excludeFromPrompt, Category: s.category,
		Amends: s.Amends,
	}
	if s.requiresLocalResources {
		status := "missing"
		if s.hasLocalResourcesGrant(policy) {
			status = "granted"
		}
		result.RequiredCapabilities = append(result.RequiredCapabilities, Grant{localResourcesCapability, status, "instance"})
	}
	switch {
	case s.problem != "":
		result.Reason = s.problem
	case !result.Enabled:
		result.Reason = "disabled"
	case !result.Available:
		result.Reason = "missing_grants"
	}
	return result
}

func (c *Catalog) List(ctx context.Context) ([]View, error) {
	policies, err := c.policies(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]View, 0, len(c.snapshotItems()))
	for _, item := range c.snapshotItems() {
		result = append(result, c.view(item, policies))
	}
	return result, nil
}

func (c *Catalog) Search(ctx context.Context, query string) ([]Skill, error) {
	policies, err := c.policies(ctx)
	if err != nil {
		return nil, err
	}
	return c.search(policies, query), nil
}

// ForModel checks the saved skill dependencies and builds the discovery list
// from the same policy snapshot.
func (c *Catalog) ForModel(ctx context.Context, used map[string]string) ([]Skill, error) {
	policies, err := c.policies(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.checkUses(policies, used); err != nil {
		return nil, err
	}
	result := c.search(policies, "")
	result = slices.DeleteFunc(result, func(item Skill) bool { return item.excludeFromPrompt })
	return result, nil
}

func (c *Catalog) search(policies map[string]Policy, query string) []Skill {
	result := make([]Skill, 0)
	query = strings.ToLower(query)
	for _, item := range c.snapshotItems() {
		if item.permits(storedPolicy(policies, item.ID)) &&
			strings.Contains(strings.ToLower(item.ID+" "+item.Name+" "+item.Description+" "+item.Amends), query) &&
			c.baseAvailable(item, policies) {
			result = append(result, item)
		}
	}
	return result
}

func (c *Catalog) Open(ctx context.Context, id string) (Skill, error) {
	item, err := c.find(id)
	if err != nil {
		return Skill{}, err
	}
	if item.Amends != "" {
		policies, err := c.policies(ctx)
		if err != nil {
			return Skill{}, err
		}
		if !c.view(item, policies).Available {
			return Skill{}, ErrUnavailable
		}
		return item, nil
	}
	policy, err := c.store.SkillPolicy(ctx, id)
	if err != nil {
		return Skill{}, err
	}
	if !item.permits(policy) {
		return Skill{}, ErrUnavailable
	}
	return item, nil
}

func (c *Catalog) CheckUses(ctx context.Context, used map[string]string) error {
	if len(used) == 0 {
		return nil
	}
	policies, err := c.policies(ctx)
	if err != nil {
		return err
	}
	return c.checkUses(policies, used)
}

func (c *Catalog) checkUses(policies map[string]Policy, used map[string]string) error {
	for id, version := range used {
		item, err := c.find(id)
		if err != nil || (version != "" || item.requiresLocalResources) && version != item.Version ||
			!item.permits(storedPolicy(policies, id)) || !c.baseAvailable(item, policies) {
			return ErrUnavailable
		}
	}
	return nil
}

// Change updates either enablement or one declared capability using the
// revision shared by both operations.
type Change struct {
	Revision   int64
	Version    string
	Enabled    *bool
	Capability string
	Granted    bool
}

func (c *Catalog) Update(ctx context.Context, id string, change Change) (View, error) {
	item, err := c.find(id)
	if err != nil {
		return View{}, err
	}
	if item.problem != "" {
		return View{}, recorderr.ErrConflict
	}
	if change.Capability != "" && (change.Capability != localResources || !item.requiresLocalResources) {
		return View{}, recorderr.ErrNotFound
	}
	if change.Capability != "" && change.Version != item.Version {
		return View{}, recorderr.ErrConflict
	}
	if change.Revision < 0 || (change.Enabled == nil) == (change.Capability == "") {
		return View{}, recorderr.ErrInvalid
	}
	policy, err := c.store.SkillPolicy(ctx, id)
	if err != nil {
		return View{}, err
	}
	if policy.Revision != change.Revision {
		return View{}, recorderr.ErrConflict
	}
	if policy.GrantVersion != item.Version {
		policy.GrantVersion, policy.Grants = item.Version, nil
	}
	switch {
	case change.Enabled != nil:
		policy.Enabled = *change.Enabled
	case change.Granted:
		policy.Grants = []string{change.Capability}
	default:
		policy.Grants = nil
	}
	saved, err := c.store.SaveSkillPolicy(ctx, id, policy, change.Revision)
	if err != nil {
		return View{}, err
	}
	if item.Amends != "" {
		policies, err := c.policies(ctx)
		if err != nil {
			return View{}, err
		}
		return c.view(item, policies), nil
	}
	return item.view(saved), nil
}

func NewLiveCatalog(load func() []Skill, store PolicyStore) *Catalog {
	return &Catalog{current: load, store: store}
}
func (c *Catalog) snapshotItems() []Skill {
	if c.current != nil {
		return c.current()
	}
	return c.items
}
