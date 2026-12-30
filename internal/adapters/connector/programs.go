package connector

import (
	"context"
	"os/exec"

	"github.com/dearsprout/sprout/internal/adapters/connector/services"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	setupdata "github.com/dearsprout/sprout/internal/features/setup/contract"
)

// Check only program availability. Listing programs must not run a login probe.
func (c *Catalog) Programs() []setupdata.Program {
	out := []setupdata.Program{}
	for _, e := range c.entries {
		if e.Definition.ID == "netease_music" && e.binding != nil && e.binding.local != nil {
			_, err := exec.LookPath("node")
			music, ok := e.binding.local.providers[e.Definition.ID].service.Music.(services.MusicCLI)
			out = append(out,
				setupdata.Program{Connector: e.Definition.ID, Command: "node", Installed: err == nil},
				setupdata.Program{Connector: e.Definition.ID, Command: "ncm-cli", Installed: ok && music.Program() != ""},
			)
		}
		if e.binding == nil || e.binding.cli == nil {
			continue
		}
		out = append(out, e.binding.cli.Inventory())
	}
	return out
}

func (c *Catalog) Install(ctx context.Context, id string, notify func()) (cc.Entry, bool, error) {
	entry, err := c.find(id)
	if err != nil || entry.binding == nil || entry.binding.cli == nil {
		return cc.Entry{}, false, cc.ErrNotFound
	}
	status, pending, err := entry.binding.cli.BeginInstall(ctx, notify)
	if err != nil {
		return cc.Entry{}, false, err
	}
	if !pending {
		result, err := c.Get(ctx, id)
		return result, false, err
	}
	return entry.project(cliStatus(status)), true, nil
}
