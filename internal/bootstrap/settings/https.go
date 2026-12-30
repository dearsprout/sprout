package settings

import (
	"context"

	"github.com/dearsprout/sprout/internal/bootstrap/service"
	"github.com/dearsprout/sprout/internal/config"
)

func editHTTPS(raw []byte, enabled bool) ([]byte, error) {
	return config.EditSetting(raw, []string{"settings", "https"}, enabled)
}

// SaveHTTPS publishes the TLS state only after the new configuration is durable.
func (s LiveModels) SaveHTTPS(ctx context.Context, enabled bool, publish func()) error {
	return s.saveServiceSetting(ctx, []string{"settings", "https"}, enabled, publish)
}

func (cfg Options) SaveHTTPSOffline(enabled bool) error {
	if cfg.ConfigRevision == 0 {
		raw, err := editHTTPS([]byte(config.InitialConfig), enabled)
		if err != nil {
			return err
		}
		return service.PublishCredential(cfg.ConfigPath, raw, false)
	}
	f, err := lockConfig(cfg, cfg.ConfigRevision)
	if err != nil {
		return err
	}
	defer f.Close()
	raw, err := f.read()
	if err != nil {
		return err
	}
	edited, err := editHTTPS(raw, enabled)
	if err != nil {
		return err
	}
	return service.PublishCredential(cfg.ConfigPath, edited, true)
}
