package settings

import (
	"errors"

	"github.com/dearsprout/sprout/internal/bootstrap/service"
	"github.com/dearsprout/sprout/internal/config"
)

func (cfg Options) InitListen(address string) error {
	if cfg.ConfigRevision != 0 {
		return errors.New("已有配置，无法覆盖监听地址。")
	}
	if _, err := Loader().Load(cfg.Home, "", map[string]string{"SPROUT_LISTEN": address}); err != nil {
		return err
	}
	if err := service.EnsureHome(cfg.Home); err != nil {
		return err
	}
	raw, err := config.EditSetting([]byte(config.InitialConfig), []string{"settings", "listen"}, address)
	if err != nil {
		return err
	}
	return service.PublishCredential(cfg.ConfigPath, raw, false)
}
