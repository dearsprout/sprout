package bootstrap

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"

	"github.com/dearsprout/sprout/extensions"
	"github.com/dearsprout/sprout/internal/adapters/skinfs"
	"github.com/dearsprout/sprout/internal/features/skins"
	"github.com/dearsprout/sprout/internal/registry"
)

func skinSources(builtin fs.FS, home, workspace, assistantHome string, logger *slog.Logger) skins.Sources {
	instance := skinfs.Directory{Base: home, Prefix: "extensions/skins"}
	local := skinfs.Directory{Base: workspace, Prefix: "skins"}
	drafts := skinfs.Directory{Base: assistantHome, Prefix: "workspace/skins"}
	return skins.Sources{
		Changed: registry.SkinChanges(instance, local),
		Scan: func(parse skins.ParsePackage, skip func(string, string, error)) map[string]*skins.Package {
			return registry.LoadSkins(builtin, instance, local, parse, skip)
		},
		// Resolve the private tool workspace once per install, so a draft
		// cannot pick up files from the public extension level mid-read.
		Drafts: func(id string) fs.FS {
			if _, err := fs.Stat(drafts, id); errors.Is(err, fs.ErrNotExist) {
				return local
			}
			return drafts
		},
		Instance: instance,
		Logger:   logger,
	}
}

func (g *generation) openSkins(ctx context.Context) error {
	builtin, err := fs.Sub(extensions.Skins, "skins")
	if err != nil {
		return err
	}
	g.skins, err = skins.New(ctx, g.store, skinSources(builtin, g.cfg.Home, g.cfg.WorkspaceDir, g.cfg.AssistantHome(), g.log))
	if err != nil {
		return err
	}
	watch, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); g.skins.Watch(watch) }()
	g.onClose(func() { cancel(); <-done })
	return nil
}
