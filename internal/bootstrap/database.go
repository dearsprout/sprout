package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/dearsprout/sprout/internal/adapters/artifactfiles"
	sqlitepkg "github.com/dearsprout/sprout/internal/adapters/sqlite"
	policies "github.com/dearsprout/sprout/internal/bootstrap/policies"
	"github.com/dearsprout/sprout/internal/bootstrap/service"
	"github.com/dearsprout/sprout/internal/bootstrap/settings"
	"github.com/dearsprout/sprout/internal/bootstrap/update"
)

func openDB(ctx context.Context, cfg settings.Options) (*sqlitepkg.Store, error) {
	if cfg.DatabasePath == "" {
		return nil, errors.New("set SPROUT_DATABASE_PATH to an absolute local database path")
	}
	store, err := sqlitepkg.Open(ctx, cfg.DatabasePath, policies.New())
	if err != nil {
		// A driver may include the supplied DSN in its error.
		return nil, errors.New("could not open SQLite; check SPROUT_DATABASE_PATH")
	}

	store.Files = artifactfiles.New(cfg.AssistantHome())
	return store, nil
}

func Doctor(ctx context.Context, cfg settings.Options) error {
	_, err := settings.Diagnose(ctx, cfg, false)
	return err
}

func Migrate(ctx context.Context, cfg settings.Options) error {
	if err := service.EnsureHome(cfg.Home); err != nil {
		return err
	}
	unlock, err := service.Lock(cfg.Home, service.DaemonLock)
	if err != nil {
		return err
	}
	defer unlock()
	id := os.Getenv("SPROUT_MIGRATION_ID")
	j, e := update.LoadJournal(cfg.Home)
	if e != nil {
		return e
	}
	if j == nil && id != "" || j != nil && (j.Phase != "migrating" || j.Update.OperationID != id) {
		return update.Busy()
	}
	if err := cfg.InitializeInstance(); err != nil {
		return err
	}
	if err := settings.EnsureAssistantHome(cfg.Config); err != nil {
		return err
	}
	store, err := openDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		return fmt.Errorf("migrate SQLite: %w", err)
	}
	return nil
}
