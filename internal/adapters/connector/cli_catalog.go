package connector

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"slices"

	"github.com/dearsprout/sprout/internal/adapters/connector/cli"
	"github.com/dearsprout/sprout/internal/adapters/connector/internal/manifest"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

func (c *Catalog) WithCLI(ctx context.Context, ids []string, builtin fs.FS, home, assistant string, run cc.CLIRunner, download http.RoundTripper) (*Catalog, error) {
	return c.withCLI(ctx, ids, builtin, home, assistant, run, cli.TrustedProgram, download)
}

func (c *Catalog) withCLI(ctx context.Context, ids []string, builtin fs.FS, home, assistant string, run cc.CLIRunner, resolve func(string) (string, error), download http.RoundTripper) (*Catalog, error) {
	entries := slices.Clone(c.entries)
	taken := map[string]bool{}
	categories := map[string]string{}
	for _, e := range entries {
		taken[e.Definition.ID] = true
		if cat := e.Definition.Category; cat != nil {
			categories[cat.ID] = cat.Title
		}
	}
	for _, id := range ids {
		if !manifest.ValidID.MatchString(id) || taken[id] {
			continue
		}
		taken[id] = true
		r := cli.New(ctx, id, home, assistant, builtin, run, resolve, download)
		pkg, err := loadCLI(r)
		if cat := pkg.Definition.Category; cat != nil && err == nil {
			if name := categories[cat.ID]; name != "" && cat.Title != name {
				err = errors.New("连接器分类名称冲突")
			} else {
				categories[cat.ID] = cat.Title
			}
		}
		if err != nil {
			reason := err.Error()
			def := cc.Definition{ID: id, Name: id, ManagementKind: cc.Auth}
			if pkg.Definition.ID == id {
				def.Name = pkg.Definition.Name
				def.Description = pkg.Definition.Description
			}
			entries = append(entries, Registration{Definition: def, Status: func(context.Context) (Status, error) { return Status{UnavailableReason: reason}, nil }})
			continue
		}
		b := &packageBinding{local: c.local, pkg: pkg, cli: r}
		entries = append(entries, Registration{Definition: pkg.Definition, binding: b, Status: func(ctx context.Context) (Status, error) {
			st, err := r.Status(ctx)
			return cliStatus(st), err
		}})
	}
	result, err := New(entries...)
	if err == nil {
		result.local = c.local
	}
	return result, err
}

func loadCLI(r *cli.Runtime) (Package, error) {
	files, err := r.Source()
	if err != nil {
		return Package{}, err
	}
	pkg, options, err := parseCLI(files, r.ID)
	if err != nil {
		return Package{}, err
	}
	r.Configure(files, options, pkg.Executable)
	return pkg, nil
}

func (c *Catalog) cliFor(id string) *cli.Runtime {
	if e, err := c.find(id); err == nil && e.binding != nil {
		return e.binding.cli
	}
	return nil
}
func (c *Catalog) CLICommands(ctx context.Context, id string, ignoreOverrides bool) (string, []cc.Command, error) {
	r := c.cliFor(id)
	if r == nil {
		return "", nil, nil
	}
	if !r.Unchanged() || r.Executable() == "" {
		return "", nil, cc.ErrUnavailable
	}
	commands, err := c.Commands(ctx, id)
	if err != nil {
		return "", nil, err
	}
	tree, err := c.MethodPermissions(ctx, id)
	if err != nil {
		return "", nil, err
	}
	for i, cmd := range commands {
		mode, err := tree.InvocationMode(cmd.Method, cmd.Permission, ignoreOverrides)
		if err != nil {
			return "", nil, err
		}
		commands[i].Permission = mode
		commands[i].BackgroundRead = cmd.BackgroundRead && mode == "allow"
	}
	return r.Manual, commands, nil
}

func cliStatus(st cli.Status) Status {
	return Status{Available: st.Available, RemoteConnected: st.RemoteConnected, RemoteNeedsReauth: st.RemoteNeedsReauth, Installation: st.Installation, UnavailableReason: st.UnavailableReason}
}
