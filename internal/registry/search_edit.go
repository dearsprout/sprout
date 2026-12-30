package registry

import (
	"crypto/sha256"
	"io/fs"
	"maps"
	"reflect"

	"gopkg.in/yaml.v3"
)

// SearchInfo is host-only provenance. An instance definition without amends
// owns its destination, so it must never be converted to an amendment.
type SearchInfo struct {
	Builtin        bool
	Editable       bool
	Workspace      bool
	Defaults       SearchSource
	InstanceDigest [32]byte
	Fields         map[string]string
}

func (c *Catalog) recordSearchSource(id string, rank int, raw []byte, def SearchSource) {
	var keys map[string]yaml.Node
	if yaml.Unmarshal(raw, &keys) != nil {
		return
	}
	info := c.searchInfo[id]
	if rank == 0 {
		info.Builtin = true
		info.Defaults = def.Clone()
	}
	info.Workspace = rank == 2
	info.Editable = info.Builtin && (rank == 0 || rank == 1 && keys["amends"].Value == id)
	if rank == 1 {
		info.InstanceDigest = sha256.Sum256(raw)
	}
	if keys["amends"].Value == "" {
		info.Fields = map[string]string{}
	}
	for key := range keys {
		info.Fields[key] = []string{"default", "file", "workspace"}[rank]
	}
	c.searchInfo[id] = info
}

func (c *Catalog) SearchInfo(id string) SearchInfo {
	info := c.searchInfo[id]
	info.Fields = maps.Clone(info.Fields)
	info.Defaults = info.Defaults.Clone()
	return info
}

// The entry supplies only the name and type used during directory iteration.
// Its bytes come from the staged amendment, never the live file.
type amendment struct {
	fs.DirEntry
	id  string
	raw []byte
}

func (a *amendment) Name() string      { return a.id + ".yaml" }
func (a *amendment) Type() fs.FileMode { return 0 }

// UpdateSearch validates a complete candidate before the caller publishes
// its file. No work can observe a half-built engine list.
func (l *Live[T]) UpdateSearch(expected *T, want SearchSource, raw []byte, commit func() error) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.Load() != expected || l.catalog == nil || !l.catalog.SearchInfo(want.ID).Editable || len(raw) > 256<<10 {
		return fs.ErrInvalid
	}
	old := l.catalog.search[want.ID]
	old.Enabled, old.Weight = want.Enabled, want.Weight
	if !reflect.DeepEqual(old, want) {
		return fs.ErrInvalid
	}
	base, err := l.sources.Load()
	if err != nil || base.Version() != l.catalog.Version() {
		return fs.ErrInvalid
	}
	next, err := l.sources.load(&amendment{id: want.ID, raw: raw})
	if err != nil || !next.SearchInfo(want.ID).Editable || !reflect.DeepEqual(next.search[want.ID], want) {
		return fs.ErrInvalid
	}
	next.generation = l.catalog.Generation() + 1
	built, err := l.build(next, expected)
	if err != nil {
		return err
	}
	if err = commit(); err != nil {
		return err
	}
	l.catalog = next
	l.current.Store(built)
	return nil
}
