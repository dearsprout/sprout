package bootstrap

import (
	"context"
	"log/slog"

	localhttps "github.com/dearsprout/sprout/internal/bootstrap/https"
	"github.com/dearsprout/sprout/internal/bootstrap/service"
	"github.com/dearsprout/sprout/internal/bootstrap/settings"
	"github.com/dearsprout/sprout/internal/bootstrap/update"
	"github.com/dearsprout/sprout/internal/transport/cli/control"
)

// Commands binds the resolved configuration to each privileged operation.
func Commands() control.Host {
	host := service.Host()
	host.Preflight = update.RecoverBeforeLoad
	host.Defaults = func(home, path string) (control.Defaults, error) {
		f, _, err := settings.Loader().ReadConfigFile(home, path)
		return control.Defaults{Commands: f.Commands, CLI: f.CLI}, err
	}
	host.Load = func(home, path string, overrides map[string]string) (control.Instance, error) {
		cfg, err := settings.Load(home, path, overrides)
		if err != nil {
			return control.Instance{}, err
		}
		return control.Instance{Home: cfg.Home, ConfigPath: cfg.ConfigPath, CacheRoot: cfg.CacheRoot, CacheDir: cfg.CacheDir(), AssistantHome: cfg.AssistantHome(), WorkspaceDir: cfg.WorkspaceDir, DatabasePath: cfg.DatabasePath, Overrides: cfg.Overrides,
			Autostart: func(ctx context.Context, op string, noStart bool) (control.AutostartStatus, error) {
				return service.Autostart(ctx, cfg.Config, op, noStart)
			},
			InitListen: cfg.InitListen, Update: cfg.UpdateOptions().Command,
			GenerateAccessToken: cfg.GenerateAccessToken,
			HTTPS: func(ctx context.Context, op string) (control.HTTPSResult, error) {
				return localhttps.Command(ctx, cfg.Config, op, cfg.SaveHTTPSOffline)
			},
			Run: func(ctx context.Context, log *slog.Logger) error { return Run(ctx, cfg, log) },
			Diagnose: func(ctx context.Context, probe bool) ([]control.Diagnostic, error) {
				return settings.Diagnose(ctx, cfg, probe)
			},
			Migrate: func(ctx context.Context) error { return Migrate(ctx, cfg) },
		}, nil
	}
	return host
}
