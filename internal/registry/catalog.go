// Package registry assembles immutable data. Code and the maximum
// authority of each definition come exclusively from the host.
package registry

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/capabilities/connector"
	"github.com/dearsprout/sprout/internal/capabilities/mcp"
	"github.com/dearsprout/sprout/internal/capabilities/skill"
	"github.com/dearsprout/sprout/internal/capabilities/web"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
	"gopkg.in/yaml.v3"
	"io"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
)

type Level struct {
	Name string
	FS   fs.FS
}

// SearchSource is a definition only. Bootstrap supplies engines and resolves secrets.
type SearchSource = web.SourceDef

var definitionDirs = [...]string{"agents", "prompts", "skills", "mcp", "connectors", "search-sources"}

type Catalog struct {
	trees      []tree
	loaded     [3]int // Before overrides, in builtin, instance, workspace order.
	levels     []Level
	reload     func() (*Catalog, error)
	agents     map[string]agent.Def
	prompts    map[string]prompt.Block
	skills     map[string]skill.Skill
	search     map[string]SearchSource
	searchInfo map[string]SearchInfo
	servers    map[string]mcp.ServerConfig
	connectors map[string]connector.Manifest
	revision   string
	generation uint64
}

var identifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

func Load(levels []Level) (*Catalog, error) { return load(levels, nil, nil) }
func load(levels []Level, blocks []prompt.Block, managed []skill.Skill) (*Catalog, error) {
	return loadCandidate(levels, blocks, managed, nil)
}
func loadCandidate(levels []Level, blocks []prompt.Block, managed []skill.Skill, edit *amendment) (*Catalog, error) {
	c := &Catalog{searchInfo: map[string]SearchInfo{}, levels: slices.Clone(levels), agents: map[string]agent.Def{}, prompts: map[string]prompt.Block{}, skills: map[string]skill.Skill{}, search: map[string]SearchSource{}, servers: map[string]mcp.ServerConfig{}, connectors: map[string]connector.Manifest{}}
	last := -1
	h := sha256.New()
	for _, b := range blocks {
		switch b.Source {
		case "override", "instance":
			c.loaded[1]++
		case "workspace":
			c.loaded[2]++
		default:
			c.loaded[0]++
		}
		c.prompts[b.ID] = b
		fmt.Fprintln(h, b.Source, b.ID, b.Digest)
	}
	for _, v := range managed {
		c.skills[v.ID] = v
		fmt.Fprintln(h, v.ID, v.Version)
	}
	for _, l := range levels {
		rank := slices.Index([]string{"builtin", "instance", "workspace"}, l.Name)
		if rank <= last || l.FS == nil {
			return nil, errors.New("invalid extension precedence")
		}
		last = rank
		for _, dir := range definitionDirs {
			// Private CLI packages have per-package failure isolation and a
			// separate approval-bound lifecycle, outside the agent snapshot.
			if dir == "connectors" && l.Name == "instance" {
				continue
			}
			entries, err := fs.ReadDir(l.FS, dir)
			if errors.Is(err, fs.ErrNotExist) {
				if edit == nil || rank != 1 || dir != "search-sources" {
					continue
				}
				err = nil
			}
			if err != nil {
				return nil, err
			}
			if dir == "prompts" {
				src, err := fs.Sub(l.FS, dir)
				if err != nil {
					return nil, err
				}
				blocks, err := prompt.Parse(src)
				if err != nil {
					return nil, err
				}
				for _, b := range blocks {
					c.loaded[rank]++
					b.Source = l.Name
					c.prompts[b.ID] = b
					fmt.Fprintln(h, l.Name, dir, b.ID, b.Digest)
				}
				continue
			}
			if edit != nil && rank == 1 && dir == "search-sources" {
				i, found := slices.BinarySearchFunc(entries, edit.Name(), func(e fs.DirEntry, s string) int { return strings.Compare(e.Name(), s) })
				if !found {
					entries = slices.Insert(entries, i, fs.DirEntry(edit))
				}
			}
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), ".") {
					continue
				}
				if e.Type()&fs.ModeSymlink != 0 {
					return nil, fs.ErrInvalid
				}
				file := path.Join(dir, e.Name())
				id := e.Name()
				switch dir {
				case "agents", "mcp", "search-sources":
					ext := map[string]string{"agents": ".md", "mcp": ".yaml", "search-sources": ".yaml"}[dir]
					if !strings.HasSuffix(id, ext) {
						continue
					}
					id = strings.TrimSuffix(id, ext)
				case "connectors":
					if !e.IsDir() {
						continue
					}
					file += "/" + strings.TrimSuffix(dir, "s") + ".yaml"
				case "skills":
					if !e.IsDir() {
						continue
					}
					sub, err := fs.Sub(l.FS, file)
					if err != nil {
						return nil, err
					}
					s, err := skill.Parse(sub)
					if err != nil {
						return nil, fmt.Errorf("%s: %w", file, err)
					}
					if s.ID != id {
						return nil, fmt.Errorf("skill name mismatch in %s", file)
					}
					if _, exists := c.skills[id]; exists {
						return nil, fmt.Errorf("duplicate skill %s", id)
					}
					c.loaded[rank]++
					c.skills[id] = s
					fmt.Fprintln(h, l.Name, file, s.Version)
					continue
				}
				if !identifier.MatchString(id) {
					return nil, fs.ErrInvalid
				}
				var b []byte
				if edit != nil && rank == 1 && dir == "search-sources" && e.Name() == edit.Name() {
					b = edit.raw
				} else {
					info, err := fs.Stat(l.FS, file)
					if err != nil {
						return nil, err
					}
					if !info.Mode().IsRegular() || info.Size() > 256<<10 {
						return nil, fs.ErrInvalid
					}
					b, err = fs.ReadFile(l.FS, file)
					if err != nil {
						return nil, err
					}
				}
				c.loaded[rank]++
				fmt.Fprintf(h, "%s/%s %x\n", l.Name, file, sha256.Sum256(b))
				switch dir {
				case "agents":
					a, err := agent.ParseDef(id, b, c.agents[id], decodeAgent)
					if err != nil {
						return nil, fmt.Errorf("%s: %w", file, err)
					}
					if !slices.Contains([]string{"main", "background", "summary", "browser"}, a.ModelRole) {
						return nil, fs.ErrInvalid
					}
					if a.Enabled != nil && !*a.Enabled {
						delete(c.agents, id)
						continue
					}
					a.Enabled = nil
					c.agents[id] = a
				case "search-sources":
					source, err := web.ParseSource(id, b, c.search[id], strictDecode)
					if err != nil || rank == 2 && source.Secret != "" && source.Active() {
						return nil, fmt.Errorf("invalid or privileged search definition %s", file)
					}
					c.recordSearchSource(id, rank, b, source)
					c.search[id] = source
				case "mcp":
					v, err := mcp.Parse(b)
					if err != nil {
						return nil, err
					}
					if v.ID != id {
						return nil, fs.ErrInvalid
					}
					c.servers[id] = v
				case "connectors":
					v, err := connector.ParseManifest(b)
					if err != nil {
						return nil, err
					}
					if v.ID != id {
						return nil, fs.ErrInvalid
					}
					c.connectors[id] = v
				}
			}
		}
	}
	for _, s := range c.skills {
		if s.Body != "" && s.Amends != "" && !s.AmendsRevision(c.skills[s.Amends]) {
			return nil, fmt.Errorf("unverified amendment %s", s.ID)
		}
	}
	for _, a := range c.agents {
		for _, id := range a.Resources {
			if id == "*" {
				continue
			}
			if s, ok := c.skills[id]; !ok || !s.Usable() {
				return nil, fmt.Errorf("unavailable skill %q", id)
			}
		}
		if _, err := c.Prompts(a.Prompts); err != nil {
			return nil, err
		}
	}
	c.generation = 1
	c.revision = fmt.Sprintf("%x", h.Sum(nil))
	return c, nil
}
func selectKeys[T any](data map[string]T, ids []string) ([]T, error) {
	if slices.Contains(ids, "*") {
		ids = slices.Sorted(maps.Keys(data))
	}
	result := make([]T, 0, len(ids))
	for _, id := range ids {
		v, ok := data[id]
		if !ok {
			return nil, fmt.Errorf("unknown extension %q", id)
		}
		result = append(result, v)
	}
	return result, nil
}
func all[T any](m map[string]T) []T { v, _ := selectKeys(m, []string{"*"}); return v }
func (c *Catalog) Agent(id string) (agent.Def, bool) {
	a, ok := c.agents[id]
	a.Budget.Retries = maps.Clone(a.Budget.Retries)
	a.Budget.Notices = maps.Clone(a.Budget.Notices)
	a.Tools = slices.Clone(a.Tools)
	a.Resources = slices.Clone(a.Resources)
	a.Prompts = slices.Clone(a.Prompts)
	return a, ok
}
func (c *Catalog) Agents() []agent.Def {
	var out []agent.Def
	for _, id := range slices.Sorted(maps.Keys(c.agents)) {
		a, _ := c.Agent(id)
		out = append(out, a)
	}
	return out
}
func (c *Catalog) Prompts(ids []string) ([]prompt.Block, error) { return selectKeys(c.prompts, ids) }
func (c *Catalog) Skills(ids []string) ([]skill.Skill, error)   { return selectKeys(c.skills, ids) }
func (c *Catalog) SearchSources() []SearchSource {
	out := all(c.search)
	for i, d := range out {
		out[i] = d.Clone()
	}
	return out
}
func (c *Catalog) MCPServers() []mcp.ServerConfig {
	out := all(c.servers)
	for i := range out {
		out[i].Args = slices.Clone(out[i].Args)
	}
	return out
}
func (c *Catalog) Connectors() []connector.Manifest { return all(c.connectors) }

// Version identifies content across restarts. Generation orders accepted
// publications in the current watch, including a return to prior content.
func (c *Catalog) Version() string    { return c.revision }
func (c *Catalog) Generation() uint64 { return c.generation }
func strictDecode(raw []byte, out any) error {
	d := yaml.NewDecoder(strings.NewReader(string(raw)))
	d.KnownFields(true)
	if err := d.Decode(out); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return fs.ErrInvalid
	}
	return nil
}

// The host maps the public declaration syntax to the kernel's resource scope.
func decodeAgent(raw []byte, out any) error {
	def, ok := out.(*agent.Def)
	if !ok {
		return strictDecode(raw, out)
	}
	wire := struct {
		agent.Def `yaml:",inline"`
		Skills    []string `yaml:"skills"`
	}{*def, def.Resources}
	if err := strictDecode(raw, &wire); err != nil {
		return err
	}
	*def = wire.Def
	def.Resources = wire.Skills
	return nil
}
