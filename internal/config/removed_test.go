package config

import (
	"testing"
)

func TestRemovedModelConfigurationIsRejected(t *testing.T) {
	for _, raw := range []string{"model_roles: {}", "settings: {model_api_key: x}", "settings: {voice_providers: '[]'}", "security: {services: {}}", "model: {feed_preparation: {}}"} {
		var f FileConfig
		if testLoader.decodeConfig([]byte("version: 1\n"+raw), &f) == nil {
			if len(f.Settings) == 0 {
				t.Fatal("old structure accepted", raw)
			}
			for k := range f.Settings {
				if validFileSetting(k) {
					t.Fatal("old setting accepted", k)
				}
			}
		}
	}
}
