package speech

import (
	outbound "github.com/dearsprout/sprout/internal/adapters/network"
)

func fixtureNewASR(cfg ASRConfig) (*ASR, error) {
	r, err := outbound.New(outbound.Config{})
	if err != nil {
		return nil, err
	}
	cfg.Network = r
	return NewASR(cfg)
}
