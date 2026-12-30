package registry

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/capabilities/skill"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
	"io/fs"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

type Sources struct {
	Builtin, Instance, Workspace fs.FS
	Overrides, InstalledFiles    fs.FS
	Resources                    skill.ResourceReader
	Bundled, Installed           string
	Prompts                      func() ([]prompt.Block, error)
}

func (s Sources) Load() (*Catalog, error) {
	return s.load(nil)
}
func (s Sources) load(edit *amendment) (*Catalog, error) {
	blocks, err := s.Prompts()
	if err != nil {
		return nil, err
	}
	var loaded [3]int
	managed, err := managedSkills(s.Resources, s.Bundled, s.Installed, &loaded)
	if err != nil {
		return nil, err
	}
	c, err := loadCandidate([]Level{{"builtin", s.Builtin}, {"instance", s.Instance}, {"workspace", s.Workspace}}, blocks, managed, edit)
	if err != nil {
		return nil, err
	}
	for i, n := range loaded {
		c.loaded[i] += n
	}
	c.reload = s.Load
	c.trees = s.trees()
	return c, nil
}

// Watch reports complete generations until cancellation. Rejected updates
// keep the last known generation and are retried by the publisher.
func (c *Catalog) Watch(ctx context.Context, onChange func(Change)) {
	c.watch(ctx, func(ch Change) bool { onChange(ch); return ch.Err == nil })
}
func (c *Catalog) watch(ctx context.Context, apply func(Change) bool) {
	load := c.reload
	if load == nil {
		load = func() (*Catalog, error) { return Load(c.levels) }
	}
	timer := time.NewTicker(2 * time.Second)
	defer timer.Stop()
	roots := c.trees
	if roots == nil {
		roots = levelTrees(c.levels)
	}
	changed := changes(roots)
	retry := false
	watch(ctx, timer.C, c, func() (*Catalog, error) {
		if !changed() && !retry {
			return nil, nil
		}
		retry = false
		return load()
	}, func(ch Change) bool {
		ok := apply(ch)
		retry = ch.Err != nil || !ok
		return ok
	})
}

type Change struct {
	Catalog *Catalog
	Err     error
}

func watch(ctx context.Context, ticks <-chan time.Time, last *Catalog, load func() (*Catalog, error), apply func(Change) bool) {
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-ticks:
			if !ok {
				return
			}
			next, err := load()
			if err != nil {
				apply(Change{Err: err})
				continue
			}
			if next == nil || last.Version() == next.Version() {
				continue
			}
			next.generation = last.Generation() + 1
			if apply(Change{Catalog: next}) {
				last = next
			}
		}
	}
}

// Live serializes assembly from independent change sources. Readers only
// ever observe the last complete generation.
type Live[T any] struct {
	mu      sync.Mutex
	current atomic.Pointer[T]
	catalog *Catalog
	sources Sources
	build   func(*Catalog, *T) (*T, error)
}

func (l *Live[T]) Load() *T { return l.current.Load() }
func (l *Live[T]) Update(build func(*T) (*T, error)) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	next, err := build(l.current.Load())
	if err == nil {
		l.current.Store(next)
	}
	return err
}

// Start publishes only complete, validated generations. A failed assembly
// leaves the previous version live and retries on the next tick.
func Start[T any](ctx context.Context, s Sources, build func(*Catalog, *T) (*T, error), log *slog.Logger) (*Live[T], func(), error) {
	current := &Live[T]{sources: s, build: build}
	// File watches and synchronous amendments share the same generation and
	// writer lock. A slow scan cannot restore the pre-edit source list.
	changed := changes(s.trees())
	refresh := func(force bool) error {
		current.mu.Lock()
		defer current.mu.Unlock()
		if !changed() && !force {
			return nil
		}
		c, err := s.Load()
		if err != nil {
			logRejection(ctx, log, "load", err)
			return err
		}
		if prev := current.catalog; prev != nil {
			if prev.Version() == c.Version() {
				return nil
			}
			c.generation = prev.Generation() + 1
		}
		next, err := build(c, current.Load())
		if err != nil {
			logRejection(ctx, log, "assembly", err)
			return err
		}
		current.catalog = c
		current.current.Store(next)
		log.InfoContext(ctx, "registry published", "builtin", c.loaded[0], "instance", c.loaded[1], "workspace", c.loaded[2], "generation", c.Generation(), "digest", c.Version())
		return nil
	}
	if err := refresh(true); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		retry := false
		timer := time.NewTicker(2 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				retry = refresh(retry) != nil
			}
		}
	}()
	return current, func() { cancel(); <-done }, nil
}

// Parser and assembly errors can include credentials or verbatim YAML.
func logRejection(ctx context.Context, log *slog.Logger, stage string, err error) {
	reason := "invalid_definition_or_dependency"
	switch {
	case errors.Is(err, fs.ErrPermission):
		reason = "permission_denied"
	case errors.Is(err, fs.ErrNotExist):
		reason = "missing_resource"
	case errors.Is(err, fs.ErrInvalid):
		reason = "invalid_resource"
	case stage == "assembly":
		reason = "assembly_failed"
	}
	log.WarnContext(ctx, "registry update rejected", "stage", stage, "reason", reason, telemetry.FailureAt("registry."+stage, err))
}

// Only portable definition data is bound. Policy and grants are checked live.
type snapshot struct {
	Generation  uint64
	Revision    string
	Definitions []agent.Def
	Models      map[string]agent.Model
}

func (c *Catalog) Freeze(models map[string]agent.Model) (json.RawMessage, error) {
	return json.Marshal(snapshot{c.Generation(), c.Version(), c.Agents(), models})
}
func Restore(raw json.RawMessage, blocks []prompt.Block) (*Catalog, map[string]agent.Model, error) {
	var v snapshot
	if json.Unmarshal(raw, &v) != nil || v.Revision == "" || len(v.Definitions) == 0 {
		return nil, nil, errors.New("invalid definition snapshot")
	}
	c := &Catalog{generation: v.Generation, revision: v.Revision, agents: map[string]agent.Def{}, prompts: map[string]prompt.Block{}}
	for _, a := range v.Definitions {
		c.agents[a.ID] = a
	}
	for _, b := range blocks {
		c.prompts[b.ID] = b
	}
	return c, v.Models, nil
}
