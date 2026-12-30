package contract

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

const ActionTimeout = 3 * time.Minute

var (
	ErrCapabilityForbidden = errors.New("app_capability_forbidden")
	ErrPublicSearchDenied  = errors.New("app_public_search_permission_denied")
	ErrSourceFailed        = errors.New("app_source_failed")
	ErrImageFull           = errors.New("app_image_full")
)

type Capability struct {
	Action        string   `json:"action"`
	Uses          []string `json:"uses"`
	ExpectsAction string   `json:"expectsAction,omitempty"`
}

func NormalizeCapabilities(rules []Capability) ([]Capability, error) {
	if len(rules) > MaxCommands {
		return nil, recorderr.ErrInvalid
	}
	rules = slices.Clone(rules)
	seen := map[string]bool{}
	for i := range rules {
		r := &rules[i]
		if !NamePattern.MatchString(r.Action) || seen[r.Action] || len(r.Uses) == 0 || len(r.Uses) > 5 {
			return nil, recorderr.ErrInvalid
		}
		seen[r.Action] = true
		r.Uses = slices.Sorted(slices.Values(r.Uses))
		for j, use := range r.Uses {
			if j > 0 && r.Uses[j-1] == use || !slices.Contains([]string{"inference", "search", "fetch", "image", "task"}, use) {
				return nil, recorderr.ErrInvalid
			}
		}
		if slices.Contains(r.Uses, "task") {
			if !NamePattern.MatchString(r.ExpectsAction) {
				return nil, recorderr.ErrInvalid
			}
		} else if r.ExpectsAction != "" {
			return nil, recorderr.ErrInvalid
		}
	}
	d := Definition{Capabilities: rules}
	for _, r := range rules {
		if r.ExpectsAction != "" && d.IsTaskCallback(r.Action) {
			return nil, recorderr.ErrInvalid
		}
	}
	slices.SortFunc(rules, func(a, b Capability) int { return strings.Compare(a.Action, b.Action) })
	return rules, nil
}

func (d Definition) Grant(action string) Capability {
	for _, g := range d.Capabilities {
		if g.Action == action {
			return g
		}
	}
	return Capability{}
}

func (d Definition) AllowsTask(action, callback string) bool {
	return callback != "" && d.Grant(action).ExpectsAction == callback
}

func (d Definition) IsTaskCallback(action string) bool {
	return action != "" && slices.ContainsFunc(d.Capabilities, func(r Capability) bool { return r.ExpectsAction == action })
}

func (g Capability) Public() bool {
	return slices.Contains(g.Uses, "search") || slices.Contains(g.Uses, "fetch")
}

type Request struct {
	Kind    string          `json:"kind"`
	Value   string          `json:"value"`
	Options json.RawMessage `json:"options"`
}
type Options struct {
	Limit           int             `json:"limit,omitempty"`
	ReferenceImages []string        `json:"referenceImages,omitempty"`
	Prompt          string          `json:"prompt,omitempty"`
	Input           json.RawMessage `json:"input,omitempty"`
	Schema          json.RawMessage `json:"schema,omitempty"`
	Images          []string        `json:"images,omitempty"`
	ExpectsAction   string          `json:"expectsAction,omitempty"`
}

type Invoke func(context.Context, int, Request) (json.RawMessage, error)
type Host func(context.Context, string, string, Request) (json.RawMessage, error)
type Execution struct {
	Scheduled, Callback bool
	ReadImage           func(context.Context, string) ([]byte, error)
	Invoke              Invoke
}
